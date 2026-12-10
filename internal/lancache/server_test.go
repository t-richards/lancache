package lancache

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const steamHost = "cache1-atl1.steamcontent.com"

var errUpstreamDown = errors.New("connection refused")

func newHandler(t *testing.T, cfg *config, rt roundTripFunc) (http.Handler, *atomic.Int32) {
	t.Helper()

	var calls atomic.Int32
	files, _ := newTestCache(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)

		return rt(r)
	})

	return routes(files, cfg), &calls
}

func doReq(t *testing.T, h http.Handler, host, path string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

func watchMetrics(t *testing.T, depot string, want map[*prometheus.CounterVec]float64) {
	t.Helper()

	read := func(c *prometheus.CounterVec) float64 {
		reg := prometheus.NewRegistry()
		reg.MustRegister(c.WithLabelValues(depot))

		mfs, err := reg.Gather()
		if err != nil {
			t.Fatalf("Gather: %v", err)
		}

		return mfs[0].GetMetric()[0].GetCounter().GetValue()
	}

	before := make(map[*prometheus.CounterVec]float64, len(want))
	for c := range want {
		before[c] = read(c)
	}

	t.Cleanup(func() {
		t.Helper()

		for c, inc := range want {
			if got := read(c) - before[c]; got != inc {
				t.Errorf("%s{depot=%q} increased by %v, want %v", c.WithLabelValues(depot).Desc(), depot, got, inc)
			}
		}
	})
}

func TestHeartbeatAndMetrics(t *testing.T) {
	t.Parallel()

	h, _ := newHandler(t, &config{}, okResp)
	rec := doReq(t, h, steamHost, "/lancache-heartbeat")
	if _, ok := map[string][]string(rec.Header())["X-LanCache-Processed-By"]; rec.Code != http.StatusNoContent || !ok {
		t.Errorf("got %d headers=%v, want 204 with exact X-LanCache-Processed-By", rec.Code, rec.Header())
	}

	if rec := doReq(t, metricsRoutes(), "", "/metrics"); rec.Code != http.StatusOK {
		t.Errorf("/metrics status = %d, want 200", rec.Code)
	}
}

func TestDepotCaching(t *testing.T) {
	t.Parallel()

	h, calls := newHandler(t, &config{Depots: []uint32{1001}}, okResp)
	watchMetrics(t, "1001", map[*prometheus.CounterVec]float64{
		cacheMisses:    1,
		cacheMissBytes: float64(len(chunkData)),
		cacheHits:      2,
		cacheHitBytes:  2 * float64(len(chunkData)),
	})

	for range 3 {
		rec := doReq(t, h, steamHost, "/depot/1001/chunk/abc")
		if rec.Code != http.StatusOK || rec.Body.String() != chunkData {
			t.Errorf("response = %d %q, want 200 %q", rec.Code, rec.Body.String(), chunkData)
		}
	}

	if calls.Load() != 1 {
		t.Errorf("upstream calls = %d, want 1", calls.Load())
	}
}

func TestDepotCacheKey(t *testing.T) {
	t.Parallel()

	var urls []string
	cfg := &config{CacheAll: true}
	h, calls := newHandler(t, cfg, func(r *http.Request) (*http.Response, error) {
		urls = append(urls, r.URL.String())

		return okResp(r)
	})

	// Query is sent upstream on miss; both query and host are omitted from the cache key.
	for _, r := range []struct{ host, path string }{
		{steamHost, "/depot/1005/chunk/abc?token=one"},
		{"Cache7-LAX2.SteamContent.com", "/depot/1005/chunk/abc?token=two"},
		{"a.b.steamcontent.com", "/depot/1005/chunk/abc"},
	} {
		rec := doReq(t, h, r.host, r.path)
		if rec.Code != http.StatusOK || rec.Body.String() != chunkData {
			t.Errorf("%s%s: response = %d %q", r.host, r.path, rec.Code, rec.Body.String())
		}
	}

	if want := "https://" + steamHost + "/depot/1005/chunk/abc?token=one"; calls.Load() != 1 || urls[0] != want {
		t.Errorf("upstream calls=%d urls=%q, want single %q", calls.Load(), urls, want)
	}
}

func TestDepotRedirects(t *testing.T) {
	t.Parallel()

	h, calls := newHandler(t, &config{Depots: []uint32{1001}}, okResp)
	watchMetrics(t, "1002", map[*prometheus.CounterVec]float64{cacheSkips: 1})
	rec := doReq(t, h, steamHost, "/depot/1002/chunk/abc?token=one")
	want := "https://" + steamHost + "/depot/1002/chunk/abc?token=one"

	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
		t.Errorf("got %d Location=%q, want 303 %q", rec.Code, rec.Header().Get("Location"), want)
	}

	hAll, callsAll := newHandler(t, &config{CacheAll: true}, okResp)
	for _, host := range []string{
		"example.com", "steamcontent.com", "steamcontent.com.example.com", "evilsteamcontent.com",
		"cache1%2esteamcontent.com", steamHost + ":8443", "example.com@" + steamHost, "127.0.0.1",
	} {
		if rec := doReq(t, hAll, host, "/depot/1007/chunk/abc"); rec.Code != http.StatusSeeOther {
			t.Errorf("Host %q: status = %d, want 303", host, rec.Code)
		}
	}

	if calls.Load() != 0 || callsAll.Load() != 0 {
		t.Errorf("unexpected upstream calls: %d, %d", calls.Load(), callsAll.Load())
	}
}

func TestDepotErrors(t *testing.T) {
	t.Parallel()

	cfg := &config{CacheAll: true}
	h404, _ := newHandler(t, cfg, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	})
	watchMetrics(t, "1003", map[*prometheus.CounterVec]float64{
		cacheMisses:    1,
		cacheMissBytes: 0,
		cacheHits:      0,
	})

	if rec := doReq(t, h404, steamHost, "/depot/1003/chunk/abc"); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}

	hDown, _ := newHandler(t, cfg, func(*http.Request) (*http.Response, error) { return nil, errUpstreamDown })
	rec := doReq(t, hDown, steamHost, "/depot/1004/chunk/abc")
	if rec.Code != http.StatusBadGateway || rec.Body.String() != "Bad Gateway\n" {
		t.Errorf("got %d %q, want 502 %q", rec.Code, rec.Body.String(), "Bad Gateway\n")
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()

	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_ = ln.Close()

	return ln.Addr().String()
}

func getHTTP(t *testing.T, url string) string {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			return string(body)
		} else if time.Now().After(deadline) {
			t.Fatalf("GET %s: %v", url, err)
		}
	}
}

func hello(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "hello from "+name)
	})
}

func TestRunServersLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("serves until cancelled", func(t *testing.T) {
		t.Parallel()

		one, two := freeAddr(t), freeAddr(t)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() {
			done <- runServers(ctx,
				listener{name: "one", addr: one, handler: hello("one")},
				listener{name: "two", addr: two, handler: hello("two")},
			)
		}()

		for name, addr := range map[string]string{"one": one, "two": two} {
			if got := getHTTP(t, "http://"+addr+"/"); got != "hello from "+name {
				t.Errorf("GET %s = %q, want %q", addr, got, "hello from "+name)
			}
		}

		cancel()
		if err := <-done; err != nil {
			t.Errorf("runServers = %v, want nil", err)
		}
	})

	t.Run("stops all listeners on failure", func(t *testing.T) {
		t.Parallel()

		taken, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer func() { _ = taken.Close() }()

		err = runServers(t.Context(),
			listener{name: "fine", addr: freeAddr(t), handler: hello("fine")},
			listener{name: "broken", addr: taken.Addr().String(), handler: hello("broken")},
		)
		if err == nil || !strings.Contains(err.Error(), "broken server") {
			t.Errorf("runServers = %v, want broken server error", err)
		}
	})
}
