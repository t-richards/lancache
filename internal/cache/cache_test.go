package cache_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/t-richards/lancache/internal/cache"
)

const (
	chunkKey  = "/depot/123/chunk/abc"
	chunkData = "some chunk data"
)

var errBrokenPipe = errors.New("broken pipe")

// roundTripFunc is an upstream that answers without touching the network.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func respond(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

// newCache returns a cache in a temporary directory, along with that directory.
func newCache(t *testing.T, transport http.RoundTripper) (*cache.Cache, string) {
	t.Helper()

	dir := t.TempDir()

	store, err := cache.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	return cache.New(store, cache.NewUpstream(transport)), dir
}

// newUpstream runs an upstream server, and returns its URL for chunkKey and a
// count of the requests it's had.
func newUpstream(t *testing.T, handler http.HandlerFunc) (string, *atomic.Int32) {
	t.Helper()

	var calls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)

	return server.URL + chunkKey, &calls
}

// leftovers lists every file beneath dir.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()

	var files []string

	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, path)
		}

		return err
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}

	return files
}

// wantResult checks what a Get that should have succeeded returned.
func wantResult(t *testing.T, res cache.Result, err error, status cache.Status) {
	t.Helper()

	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if res.Status != status || res.Bytes != int64(len(chunkData)) {
		t.Errorf("Get = %v with %d bytes, want %v with %d", res.Status, res.Bytes, status, len(chunkData))
	}
}

func TestGetDownloadsOnceThenHits(t *testing.T) {
	t.Parallel()

	url, calls := newUpstream(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, chunkData)
	})
	files, dir := newCache(t, http.DefaultTransport)

	res, err := files.Get(t.Context(), chunkKey, url)
	wantResult(t, res, err, cache.Miss)

	if want := filepath.Join(dir, chunkKey); res.Path != want {
		t.Errorf("path = %q, want %q", res.Path, want)
	}

	got, err := os.ReadFile(res.Path)
	if err != nil || string(got) != chunkData {
		t.Errorf("cached file = %q, %v; want %q", got, err, chunkData)
	}

	res, err = files.Get(t.Context(), chunkKey, url)
	wantResult(t, res, err, cache.Hit)

	if n := calls.Load(); n != 1 {
		t.Errorf("upstream had %d requests, want 1", n)
	}
}

func TestGetIdentifiesItselfUpstream(t *testing.T) {
	t.Parallel()

	var userAgent atomic.Value

	url, _ := newUpstream(t, func(_ http.ResponseWriter, r *http.Request) {
		userAgent.Store(r.UserAgent())
	})
	files, _ := newCache(t, http.DefaultTransport)

	_, err := files.Get(t.Context(), chunkKey, url)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got, _ := userAgent.Load().(string); !strings.HasPrefix(got, "lancache/") {
		t.Errorf("User-Agent = %q, want lancache's", got)
	}
}

func TestGetReportsUpstreamStatus(t *testing.T) {
	t.Parallel()

	url, _ := newUpstream(t, http.NotFound)
	files, dir := newCache(t, http.DefaultTransport)

	res, err := files.Get(t.Context(), chunkKey, url)

	statusErr, ok := errors.AsType[cache.StatusError](err)
	if !ok || statusErr.Code != http.StatusNotFound {
		t.Fatalf("Get error = %v, want a StatusError for 404", err)
	}

	if res.Status != cache.Miss || res.Bytes != 0 {
		t.Errorf("Get = %v with %d bytes, want a miss with none", res.Status, res.Bytes)
	}

	if files := leftovers(t, dir); len(files) != 0 {
		t.Errorf("failed download left files behind: %v", files)
	}
}

func TestGetOutlivesItsCaller(t *testing.T) {
	t.Parallel()

	url, _ := newUpstream(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, chunkData)
	})
	files, _ := newCache(t, http.DefaultTransport)

	// The client hung up, but others may be waiting on the same download.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	res, err := files.Get(ctx, chunkKey, url)
	if err != nil || res.Status != cache.Miss {
		t.Errorf("Get = %v, %v; want a miss and no error", res.Status, err)
	}
}

func TestGetCoalescesConcurrentRequests(t *testing.T) {
	t.Parallel()

	const callers = 8

	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32

		release := make(chan struct{})
		files, _ := newCache(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			<-release

			return respond(http.StatusOK, chunkData), nil
		}))

		results := make([]cache.Result, callers)
		errs := make([]error, callers)

		var group sync.WaitGroup
		for i := range callers {
			group.Go(func() {
				results[i], errs[i] = files.Get(t.Context(), chunkKey, "https://upstream.test"+chunkKey)
			})
		}

		// Everyone is now waiting: one on upstream, the rest on that one.
		synctest.Wait()
		close(release)
		group.Wait()

		counts := map[cache.Status]int{}

		for i, res := range results {
			if errs[i] != nil {
				t.Errorf("Get %d: %v", i, errs[i])
			}

			counts[res.Status]++
		}

		if counts[cache.Miss] != 1 || counts[cache.Coalesced] != callers-1 {
			t.Errorf("statuses = %v, want 1 miss and %d coalesced", counts, callers-1)
		}

		if n := calls.Load(); n != 1 {
			t.Errorf("upstream had %d requests, want 1", n)
		}
	})
}

func TestStoreKeepsKeysInsideItsDirectory(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	store, err := cache.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	tests := []struct{ key, want string }{
		{chunkKey, "depot/123/chunk/abc"},
		{"depot/456/chunk/def", "depot/456/chunk/def"},
		{"/depot/123/../456/chunk", "depot/456/chunk"},
		{"/../../etc/passwd", "etc/passwd"},
		{"../../etc/passwd", "etc/passwd"},
	}

	for _, test := range tests {
		if got, want := store.Path(test.key), filepath.Join(dir, test.want); got != want {
			t.Errorf("Path(%q) = %q, want %q", test.key, got, want)
		}
	}
}

func TestStoreWriteLeavesNothingBehindOnFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	store, err := cache.NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Some data arrives, then the connection drops.
	src := io.MultiReader(strings.NewReader(chunkData), failingReader{errBrokenPipe})

	written, err := store.Write(chunkKey, src)
	if !errors.Is(err, errBrokenPipe) {
		t.Fatalf("Write error = %v, want %v", err, errBrokenPipe)
	}

	if written.Bytes != 0 {
		t.Errorf("Write reported %d bytes for a failed write, want 0", written.Bytes)
	}

	if _, ok := store.Lookup(chunkKey); ok {
		t.Error("Lookup found a file after a failed write")
	}

	if files := leftovers(t, dir); len(files) != 0 {
		t.Errorf("failed write left files behind: %v", files)
	}
}

func TestStoreLookupIgnoresDirectories(t *testing.T) {
	t.Parallel()

	store, err := cache.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	_, err = store.Write(chunkKey, strings.NewReader(chunkData))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	if size, ok := store.Lookup(chunkKey); !ok || size != int64(len(chunkData)) {
		t.Errorf("Lookup(%q) = %d, %v; want %d, true", chunkKey, size, ok, len(chunkData))
	}

	if _, ok := store.Lookup(filepath.Dir(chunkKey)); ok {
		t.Errorf("Lookup(%q) found a directory", filepath.Dir(chunkKey))
	}
}

// failingReader is a reader that always fails.
type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) {
	return 0, r.err
}
