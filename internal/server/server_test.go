package server_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/t-richards/lancache/internal/server"
)

// freeAddr returns a local address nothing is listening on.
func freeAddr(t *testing.T) string {
	t.Helper()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	defer func() { _ = listener.Close() }()

	return listener.Addr().String()
}

// get retries a request until the server at url is up, and returns its body.
func get(t *testing.T, url string) string {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
		if err != nil {
			t.Fatalf("create request: %v", err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			defer func() { _ = resp.Body.Close() }()

			body, _ := io.ReadAll(resp.Body)

			return string(body)
		}

		if time.Now().After(deadline) {
			t.Fatalf("GET %s: %v", url, err)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

func hello(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "hello from "+name)
	})
}

func TestRunServesUntilCancelled(t *testing.T) {
	t.Parallel()

	one, two := freeAddr(t), freeAddr(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() {
		done <- server.Run(ctx,
			server.Listener{Name: "one", Addr: one, Handler: hello("one")},
			server.Listener{Name: "two", Addr: two, Handler: hello("two")},
		)
	}()

	for name, addr := range map[string]string{"one": one, "two": two} {
		if got := get(t, "http://"+addr+"/"); got != "hello from "+name {
			t.Errorf("GET %s = %q, want a hello from %s", addr, got, name)
		}
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil after a graceful shutdown", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return after its context was cancelled")
	}
}

func TestRunStopsEverythingWhenAListenerFails(t *testing.T) {
	t.Parallel()

	// Hold a port open so the second listener can't have it.
	taken, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	defer func() { _ = taken.Close() }()

	done := make(chan error, 1)

	go func() {
		done <- server.Run(t.Context(),
			server.Listener{Name: "fine", Addr: freeAddr(t), Handler: hello("fine")},
			server.Listener{Name: "broken", Addr: taken.Addr().String(), Handler: hello("broken")},
		)
	}()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "broken server") {
			t.Errorf("Run = %v, want the broken server's failure", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run kept going after a listener failed")
	}
}
