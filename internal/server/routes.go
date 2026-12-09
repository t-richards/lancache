package server

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/t-richards/lancache/internal/cache"
	"github.com/t-richards/lancache/internal/config"
)

// Routes returns the handler for the cache server.
func Routes(files *cache.Cache, cfg *config.Config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/lancache-heartbeat", heartbeatHandler)
	mux.Handle("/depot/{depot}/", &depotHandler{files: files, config: cfg})

	return mux
}

// MetricsRoutes returns the handler for the prometheus metrics server.
func MetricsRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())

	return mux
}
