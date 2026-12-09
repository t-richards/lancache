package server_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/t-richards/lancache/internal/cache"
	"github.com/t-richards/lancache/internal/config"
	"github.com/t-richards/lancache/internal/server"
)

const (
	chunkData = "some chunk data"

	// steamHost is what clients send as the Host header; the cache's upstream
	// client is pointed at the test server instead.
	steamHost = "cache1-atl1.steamcontent.com"
)

// upstream is a stand-in for the server that clients think they're talking to.
type upstream struct {
	*httptest.Server

	calls atomic.Int32
}

func newUpstream(t *testing.T, handler http.HandlerFunc) *upstream {
	t.Helper()

	up := &upstream{}
	up.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.calls.Add(1)
		handler(w, r)
	}))
	t.Cleanup(up.Close)

	return up
}

// routes returns the cache server's handler, caching from up into a temporary
// directory.
func routes(t *testing.T, up *upstream, cfg *config.Config) http.Handler {
	t.Helper()

	store, err := cache.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	files := cache.New(store, cache.NewUpstream(upstreamTransport(t, up)))

	return server.Routes(files, cfg)
}

// upstreamTransport returns a transport that sends every request to up, as
// though steamHost resolved to it.
func upstreamTransport(t *testing.T, up *upstream) http.RoundTripper {
	t.Helper()

	// The test server's client trusts its certificate, which is for example.com.
	transport, ok := up.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatalf("test server transport is %T", up.Client().Transport)
	}

	transport = transport.Clone()
	transport.TLSClientConfig.ServerName = "example.com"

	var dialer net.Dialer

	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, up.Listener.Addr().String())
	}

	return transport
}

// request sends a GET for path to handler, from a client that resolved
// steamHost to the cache.
func request(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()

	return requestHost(t, handler, steamHost, path)
}

// requestHost is request with the given Host header.
func requestHost(t *testing.T, handler http.Handler, host, path string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec
}

// metric reads the current value of one series from the metrics server, or
// zero if it hasn't been counted yet.
func metric(t *testing.T, series string) float64 {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	server.MetricsRoutes().ServeHTTP(rec, req)

	for line := range strings.Lines(rec.Body.String()) {
		value, ok := strings.CutPrefix(line, series+" ")
		if !ok {
			continue
		}

		n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			t.Fatalf("parse %q: %v", line, err)
		}

		return n
	}

	return 0
}

// watchMetrics returns a function that checks each series has gone up by the
// amount wanted since watchMetrics was called.
func watchMetrics(t *testing.T, want map[string]float64) func() {
	t.Helper()

	before := map[string]float64{}
	for series := range want {
		before[series] = metric(t, series)
	}

	return func() {
		t.Helper()

		for series, increase := range want {
			if got := metric(t, series) - before[series]; got != increase {
				t.Errorf("%s went up by %v, want %v", series, got, increase)
			}
		}
	}
}

func serveChunk(w http.ResponseWriter, _ *http.Request) {
	_, _ = io.WriteString(w, chunkData)
}

// Each test uses its own depot, since they all count into the same metrics.

func TestHeartbeat(t *testing.T) {
	t.Parallel()

	up := newUpstream(t, serveChunk)
	rec := request(t, routes(t, up, &config.Config{}), "/lancache-heartbeat")

	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", rec.Code)
	}

	// Clients look for this header's name exactly as written, not canonicalized.
	if _, ok := map[string][]string(rec.Header())["X-LanCache-Processed-By"]; !ok {
		t.Errorf("headers = %v, want X-LanCache-Processed-By", rec.Header())
	}
}

func TestDepotCachesListedDepots(t *testing.T) {
	t.Parallel()

	up := newUpstream(t, serveChunk)
	handler := routes(t, up, &config.Config{Steam: config.SteamConfig{Depots: []uint32{1001}}})
	check := watchMetrics(t, map[string]float64{
		`lancache_cache_misses_total{depot="1001"}`:          1,
		`lancache_cache_miss_bytes_total{depot="1001"}`:      float64(len(chunkData)),
		`lancache_cache_hits_total{depot="1001"}`:            2,
		`lancache_cache_hit_bytes_total{depot="1001"}`:       2 * float64(len(chunkData)),
		`lancache_http_duration_seconds_count{depot="1001"}`: 3,
	})

	for range 3 {
		rec := request(t, handler, "/depot/1001/chunk/abc")
		if rec.Code != http.StatusOK || rec.Body.String() != chunkData {
			t.Errorf("response = %d %q, want 200 %q", rec.Code, rec.Body.String(), chunkData)
		}
	}

	if n := up.calls.Load(); n != 1 {
		t.Errorf("upstream had %d requests, want 1", n)
	}

	check()
}

func TestDepotRedirectsOtherDepotsUpstream(t *testing.T) {
	t.Parallel()

	up := newUpstream(t, serveChunk)
	handler := routes(t, up, &config.Config{Steam: config.SteamConfig{Depots: []uint32{1001}}})
	check := watchMetrics(t, map[string]float64{`lancache_cache_skips_total{depot="1002"}`: 1})
	rec := request(t, handler, "/depot/1002/chunk/abc")

	if rec.Code != http.StatusSeeOther {
		t.Errorf("status = %d, want 303", rec.Code)
	}

	if want := "https://" + steamHost + "/depot/1002/chunk/abc"; rec.Header().Get("Location") != want {
		t.Errorf("Location = %q, want %q", rec.Header().Get("Location"), want)
	}

	if n := up.calls.Load(); n != 0 {
		t.Errorf("upstream had %d requests, want none", n)
	}

	check()
}

func TestDepotPassesOnUpstreamStatus(t *testing.T) {
	t.Parallel()

	up := newUpstream(t, http.NotFound)
	handler := routes(t, up, &config.Config{Steam: config.SteamConfig{CacheAll: true}})
	check := watchMetrics(t, map[string]float64{
		`lancache_cache_misses_total{depot="1003"}`:     1,
		`lancache_cache_miss_bytes_total{depot="1003"}`: 0,
		`lancache_cache_hits_total{depot="1003"}`:       0,
	})
	rec := request(t, handler, "/depot/1003/chunk/abc")

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want upstream's 404", rec.Code)
	}

	check()
}

func TestDepotAnswersBadGatewayWhenUpstreamIsDown(t *testing.T) {
	t.Parallel()

	up := newUpstream(t, serveChunk)
	handler := routes(t, up, &config.Config{Steam: config.SteamConfig{CacheAll: true}})

	up.Close()

	rec := request(t, handler, "/depot/1004/chunk/abc")

	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}

	// The details are logged, not shown to the client.
	if got := rec.Body.String(); got != "Bad Gateway\n" {
		t.Errorf("body = %q, want only the status text", got)
	}
}

func TestDepotSendsQueryUpstreamButNotIntoCacheKey(t *testing.T) {
	t.Parallel()

	var queries []string

	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		serveChunk(w, r)
	})
	handler := routes(t, up, &config.Config{Steam: config.SteamConfig{Depots: []uint32{1005}}})

	for _, path := range []string{"/depot/1005/chunk/abc?token=one", "/depot/1005/chunk/abc?token=two"} {
		rec := request(t, handler, path)
		if rec.Code != http.StatusOK || rec.Body.String() != chunkData {
			t.Errorf("%s: response = %d %q, want 200 %q", path, rec.Code, rec.Body.String(), chunkData)
		}
	}

	// The second request differs only in its query, so it's a hit.
	if len(queries) != 1 || queries[0] != "token=one" {
		t.Errorf("upstream queries = %q, want just %q", queries, "token=one")
	}
}

func TestDepotRedirectKeepsQuery(t *testing.T) {
	t.Parallel()

	up := newUpstream(t, serveChunk)
	handler := routes(t, up, &config.Config{Steam: config.SteamConfig{Depots: []uint32{1001}}})
	rec := request(t, handler, "/depot/1006/chunk/abc?token=one")

	if want := "https://" + steamHost + "/depot/1006/chunk/abc?token=one"; rec.Header().Get("Location") != want {
		t.Errorf("Location = %q, want %q", rec.Header().Get("Location"), want)
	}
}

func TestDepotRedirectsUntrustedHostsUpstream(t *testing.T) {
	t.Parallel()

	up := newUpstream(t, serveChunk)
	handler := routes(t, up, &config.Config{Steam: config.SteamConfig{CacheAll: true}})

	for _, host := range []string{
		"example.com",
		"steamcontent.com",
		"steamcontent.com.example.com",
		"evilsteamcontent.com",
		"cache1%2esteamcontent.com",
		steamHost + ":8443",
		"example.com@" + steamHost,
		"127.0.0.1",
	} {
		rec := requestHost(t, handler, host, "/depot/1007/chunk/abc")
		if rec.Code != http.StatusSeeOther {
			t.Errorf("Host %q: status = %d, want 303", host, rec.Code)
		}
	}

	if n := up.calls.Load(); n != 0 {
		t.Errorf("upstream had %d requests, want none", n)
	}
}

func TestDepotCachesFromAnySteamContentHost(t *testing.T) {
	t.Parallel()

	up := newUpstream(t, serveChunk)
	handler := routes(t, up, &config.Config{Steam: config.SteamConfig{CacheAll: true}})

	for _, host := range []string{steamHost, "Cache7-LAX2.SteamContent.com", "a.b.steamcontent.com"} {
		rec := requestHost(t, handler, host, "/depot/1008/chunk/abc")
		if rec.Code != http.StatusOK || rec.Body.String() != chunkData {
			t.Errorf("Host %q: response = %d %q, want 200 %q", host, rec.Code, rec.Body.String(), chunkData)
		}
	}

	// The host isn't part of the cache key, so only the first was a miss.
	if n := up.calls.Load(); n != 1 {
		t.Errorf("upstream had %d requests, want 1", n)
	}
}
