package lancache

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
)

const (
	chunkKey  = "/depot/123/chunk/abc"
	chunkURL  = "https://upstream.test" + chunkKey
	chunkData = "some chunk data"
)

var errBrokenPipe = errors.New("broken pipe")

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func okResp(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(chunkData))}, nil
}

func newTestCache(t *testing.T, rt roundTripFunc) (*fileCache, string) {
	t.Helper()

	dir := t.TempDir()
	files, err := newCache(dir, rt)
	if err != nil {
		t.Fatalf("newCache: %v", err)
	}

	return files, dir
}

func assertNoFiles(t *testing.T, dir string) {
	t.Helper()

	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Errorf("unexpected file left behind: %s", path)
		}

		return err
	})
}

func TestCacheDownloadsOnceThenHits(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	files, dir := newTestCache(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if !strings.HasPrefix(r.UserAgent(), "lancache/") {
			t.Errorf("User-Agent = %q, want lancache/", r.UserAgent())
		}

		return okResp(r)
	})

	for _, want := range []cacheStatus{statusMiss, statusHit} {
		res, err := files.get(t.Context(), chunkKey, chunkURL)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if res.status != want || res.bytes != int64(len(chunkData)) {
			t.Errorf("get = %+v, want %v %d bytes", res, want, len(chunkData))
		}
	}

	got, err := os.ReadFile(filepath.Join(dir, chunkKey))
	if err != nil || string(got) != chunkData {
		t.Errorf("cached file = %q, %v; want %q", got, err, chunkData)
	}

	// Directories must not be treated as cache hits.
	if _, err := files.get(t.Context(), filepath.Dir(chunkKey), chunkURL); err == nil || calls.Load() != 2 {
		t.Errorf("dir get err=%v calls=%d, want error and 2 calls", err, calls.Load())
	}
}

func TestCacheFailuresLeaveNoFiles(t *testing.T) {
	t.Parallel()

	files, dir := newTestCache(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	})
	res, err := files.get(t.Context(), chunkKey, chunkURL)
	statusErr, ok := errors.AsType[statusError](err)
	if !ok || statusErr.code != http.StatusNotFound || res.status != statusMiss || res.bytes != 0 {
		t.Errorf("404 get = %+v, %v; want miss 0 bytes statusError{404}", res, err)
	}
	assertNoFiles(t, dir)

	files, dir = newTestCache(t, func(*http.Request) (*http.Response, error) {
		body := io.MultiReader(strings.NewReader(chunkData), iotest.ErrReader(errBrokenPipe))

		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
	})
	res, err = files.get(t.Context(), chunkKey, chunkURL)
	if !errors.Is(err, errBrokenPipe) || res.bytes != 0 {
		t.Errorf("broken read get = %+v, %v; want %v with 0 bytes", res, err, errBrokenPipe)
	}
	assertNoFiles(t, dir)
}

func TestCacheOutlivesCallerAndSanitizesKeys(t *testing.T) {
	t.Parallel()

	files, dir := newTestCache(t, okResp)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	for _, tc := range []struct{ key, want string }{
		{chunkKey, "depot/123/chunk/abc"},
		{"depot/456/chunk/def", "depot/456/chunk/def"},
		{"/depot/123/../456/chunk/ghi", "depot/456/chunk/ghi"},
		{"/../../etc/passwd", "etc/passwd"},
		{"../../etc/passwd", "etc/passwd"},
	} {
		res, err := files.get(ctx, tc.key, chunkURL)
		if err != nil || res.path != filepath.Join(dir, tc.want) {
			t.Errorf("get(%q) = %q, %v; want %q", tc.key, res.path, err, filepath.Join(dir, tc.want))
		}
	}
}

func TestCacheCoalescesConcurrentRequests(t *testing.T) {
	t.Parallel()

	const callers = 8

	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		files, _ := newTestCache(t, func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			<-release

			return okResp(r)
		})

		results := make([]cacheResult, callers)
		errs := make([]error, callers)

		var group sync.WaitGroup
		for i := range callers {
			group.Go(func() { results[i], errs[i] = files.get(t.Context(), chunkKey, chunkURL) })
		}

		synctest.Wait()
		close(release)
		group.Wait()

		counts := map[cacheStatus]int{}
		for i, res := range results {
			if errs[i] != nil {
				t.Errorf("get %d: %v", i, errs[i])
			}
			counts[res.status]++
		}

		if counts[statusMiss] != 1 || counts[statusCoalesced] != callers-1 || calls.Load() != 1 {
			t.Errorf("statuses = %v, calls = %d; want 1 miss, %d coalesced, 1 call", counts, calls.Load(), callers-1)
		}
	})
}
