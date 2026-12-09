package server

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/t-richards/lancache/internal/cache"
	"github.com/t-richards/lancache/internal/config"
)

// depotHandler serves Steam depot files, from the cache where we're caching
// them.
type depotHandler struct {
	files  *cache.Cache
	config *config.Config
}

func (h *depotHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	requests.Inc()

	start := time.Now()
	depot := r.PathValue("depot")
	logger := log.With().Str("depot", depot).Str("host", r.Host).Str("path", r.URL.Path).Logger()

	defer func() { httpDuration.WithLabelValues(depot).Observe(time.Since(start).Seconds()) }()

	upstreamURL := (&url.URL{Scheme: "https", Host: r.Host, Path: r.URL.Path, RawQuery: r.URL.RawQuery}).String()

	// Not caching this depot: send the client straight to the upstream server.
	if !h.config.ShouldCache(depot) {
		cacheSkips.WithLabelValues(depot).Inc()
		logger.Info().Msg("skip")
		http.Redirect(w, r, upstreamURL, http.StatusSeeOther)

		return
	}

	res, err := h.files.Get(r.Context(), r.URL.Path, upstreamURL)
	record(depot, res)
	logger.Info().Msg(res.Status.String())

	if err != nil {
		// Log the details, but don't expose internals to the client.
		logger.Error().Err(err).Msg("download failed")

		code := statusFor(err)
		http.Error(w, http.StatusText(code), code)

		return
	}

	http.ServeFile(w, r, res.Path)
}

// statusFor returns the HTTP status to send a client for a failed download:
// upstream's own status if it gave one, otherwise 502.
func statusFor(err error) int {
	if statusErr, ok := errors.AsType[cache.StatusError](err); ok {
		return statusErr.Code
	}

	return http.StatusBadGateway
}
