package lancache

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/errgroup"
)

const (
	steamContentDomain = "steamcontent.com"
	shutdownTimeout    = 5 * time.Second
	readHeaderTimeout  = 10 * time.Second
)

type listener struct {
	name    string
	addr    string
	handler http.Handler
}

func runServers(ctx context.Context, listeners ...listener) error {
	group, ctx := errgroup.WithContext(ctx)
	servers := make([]*http.Server, len(listeners))

	for i, ln := range listeners {
		servers[i] = &http.Server{Addr: ln.addr, Handler: ln.handler, ReadHeaderTimeout: readHeaderTimeout}

		group.Go(func() error {
			slog.Info("running server", "name", ln.name, "addr", ln.addr)
			if err := servers[i].ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("%s server: %w", ln.name, err)
			}

			return nil
		})
	}

	<-ctx.Done()
	slog.Info("shutting down", "reason", context.Cause(ctx).Error())

	shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	for i, srv := range servers {
		group.Go(func() error {
			if err := srv.Shutdown(shutCtx); err != nil {
				slog.Error("forced shutdown", "name", listeners[i].name, "err", err)
			}

			return nil
		})
	}

	return group.Wait()
}

func routes(files *fileCache, cfg *config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/lancache-heartbeat", heartbeatHandler)
	mux.HandleFunc("/depot/{depot}/", depotHandler(files, cfg))

	return mux
}

func heartbeatHandler(w http.ResponseWriter, _ *http.Request) {
	// Clients check for this header name without canonicalization.
	w.Header()["X-LanCache-Processed-By"] = []string{"lancache"}
	w.WriteHeader(http.StatusNoContent)
}

func depotHandler(files *fileCache, cfg *config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requests.Inc()

		depot := r.PathValue("depot")
		logger := slog.With("depot", depot, "host", r.Host, "path", r.URL.Path)

		defer prometheus.NewTimer(httpDuration.WithLabelValues(depot)).ObserveDuration()

		upstreamURL := (&url.URL{Scheme: "https", Host: r.Host, Path: r.URL.Path, RawQuery: r.URL.RawQuery}).String()

		if !cfg.shouldCache(depot) || !trustedHost(r.Host) {
			cacheSkips.WithLabelValues(depot).Inc()
			logger.Info("skip")
			http.Redirect(w, r, upstreamURL, http.StatusSeeOther)

			return
		}

		res, err := files.get(r.Context(), r.URL.Path, upstreamURL)
		record(depot, res)
		logger.Info(string(res.status))

		if err != nil {
			logger.Error("download failed", "err", err)

			code := http.StatusBadGateway
			if statusErr, ok := errors.AsType[statusError](err); ok {
				code = statusErr.code
			}

			http.Error(w, http.StatusText(code), code)

			return
		}

		http.ServeFile(w, r, res.path)
	}
}

func metricsRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())

	return mux
}

// trustedHost reports whether host is a bare hostname under steamContentDomain.
// Because the cache key omits the host, only Steam's servers may populate it.
func trustedHost(host string) bool {
	u, err := url.Parse("//" + host)
	if err != nil || u.Host != host || u.Port() != "" {
		return false
	}

	return strings.HasSuffix(strings.ToLower(u.Hostname()), "."+steamContentDomain)
}
