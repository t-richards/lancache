package lancache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	dirPerms              = 0755
	responseHeaderTimeout = 10 * time.Second
	upstreamTimeout       = 2 * time.Minute
	maxIdleConnsPerHost   = 10
	userAgent             = "lancache/0.0.1 (+https://trnet.cc/lancache)"
)

type cacheStatus string

const (
	statusHit       cacheStatus = "hit"
	statusMiss      cacheStatus = "miss"
	statusCoalesced cacheStatus = "coalesced"
)

type statusError struct{ code int }

func (e statusError) Error() string {
	return "upstream returned " + http.StatusText(e.code)
}

type cacheResult struct {
	status cacheStatus
	path   string
	bytes  int64
}

type fileCache struct {
	dir     string
	client  *http.Client
	flights singleflight.Group
}

func newCache(dir string, transport http.RoundTripper) (*fileCache, error) {
	if err := os.MkdirAll(dir, dirPerms); err != nil {
		return nil, fmt.Errorf("create cache directory: %w", err)
	}

	if transport == nil {
		t := &http.Transport{ForceAttemptHTTP2: true}
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			t = dt.Clone()
		}

		t.ResponseHeaderTimeout = responseHeaderTimeout
		t.MaxIdleConnsPerHost = maxIdleConnsPerHost
		transport = t
	}

	// Downloads aren't cancelled with the client's request, so bound them here.
	return &fileCache{
		dir:    dir,
		client: &http.Client{Transport: transport, Timeout: upstreamTimeout},
	}, nil
}

func (c *fileCache) get(ctx context.Context, key, url string) (cacheResult, error) {
	path := filepath.Join(c.dir, filepath.Clean("/"+key))
	if size, ok := lookup(path); ok {
		return cacheResult{status: statusHit, path: path, bytes: size}, nil
	}

	// Detached so a disconnecting client can't abort a download others need.
	ctx = context.WithoutCancel(ctx)
	res := cacheResult{status: statusCoalesced, path: path}

	_, err, _ := c.flights.Do(path, func() (any, error) {
		if size, ok := lookup(path); ok {
			res.status, res.bytes = statusHit, size

			return nil, nil
		}

		res.status = statusMiss

		n, err := c.download(ctx, path, url)
		res.bytes = n

		return nil, err
	})

	return res, err
}

func (c *fileCache) download(ctx context.Context, dst, url string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("User-Agent", userAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("request upstream: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return 0, statusError{resp.StatusCode}
	}

	return writeFile(dst, resp.Body)
}

func writeFile(dst string, src io.Reader) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dst), dirPerms); err != nil {
		return 0, fmt.Errorf("create cache dir: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return 0, fmt.Errorf("create temp file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()

	copyStart := time.Now()
	n, err := io.Copy(tmp, src)
	cacheCopyDuration.Observe(time.Since(copyStart).Seconds())

	// No fsync: on ZFS write-then-rename ordering survives a crash without it.
	finalizeStart := time.Now()
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	cacheFinalizeDuration.Observe(time.Since(finalizeStart).Seconds())
	if err != nil {
		return 0, fmt.Errorf("write cache file: %w", err)
	}

	return n, nil
}

func lookup(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}

	return info.Size(), true
}
