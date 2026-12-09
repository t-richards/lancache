package cache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Timeout for upstream to start responding.
const responseHeaderTimeout = 10 * time.Second

// Timeout for an entire upstream fetch, including reading the body.
const upstreamTimeout = 2 * time.Minute

// User-Agent sent on upstream requests.
const userAgent = "lancache/0.0.1 (+https://trnet.cc/lancache)"

var errDefaultTransport = errors.New("http.DefaultTransport is not an *http.Transport")

// StatusError is returned when the upstream server doesn't return 200 OK.
type StatusError struct{ Code int }

func (e StatusError) Error() string {
	return "upstream returned " + http.StatusText(e.Code)
}

// Upstream fetches files from the servers we're caching for.
type Upstream struct {
	client *http.Client
}

// NewTransport returns the transport used to reach upstream servers.
func NewTransport() (*http.Transport, error) {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errDefaultTransport
	}

	// Allow either HTTP/1 or HTTP/2.
	t = t.Clone()
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.Protocols.SetHTTP2(true)
	t.ResponseHeaderTimeout = responseHeaderTimeout
	t.MaxIdleConnsPerHost = 10

	return t, nil
}

// NewUpstream returns an Upstream that makes its requests over transport.
func NewUpstream(transport http.RoundTripper) *Upstream {
	// Downloads aren't cancelled with the client's request, so bound them here.
	return &Upstream{
		client: &http.Client{Transport: transport, Timeout: upstreamTimeout},
	}
}

// Open requests url and returns the response body, which the caller must
// close. Anything other than 200 OK is a StatusError.
func (u *Upstream) Open(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("User-Agent", userAgent)

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request upstream: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()

		return nil, StatusError{resp.StatusCode}
	}

	return resp.Body, nil
}
