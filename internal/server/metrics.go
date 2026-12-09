package server

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/t-richards/lancache/internal/cache"
)

// Metric labels.
const (
	LabelDepot = "depot"
)

var (
	requests = promauto.NewCounter(
		prometheus.CounterOpts{
			Name: "lancache_requests_total",
			Help: "The total number of processed requests.",
		},
	)

	httpDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "lancache_http_duration_seconds",
			Help:    "The response time of requests.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{LabelDepot},
	)

	cacheHits = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_hits_total",
			Help: "The total number of cache hits.",
		},
		[]string{LabelDepot},
	)

	cacheHitBytes = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_hit_bytes_total",
			Help: "The total number of bytes served from the cache.",
		},
		[]string{LabelDepot},
	)

	cacheMisses = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_misses_total",
			Help: "The total number of cache misses.",
		},
		[]string{LabelDepot},
	)

	cacheMissBytes = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_miss_bytes_total",
			Help: "The total number of bytes fetched from the upstream server.",
		},
		[]string{LabelDepot},
	)

	cacheSkips = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_skips_total",
			Help: "The total number of cache skips.",
		},
		[]string{LabelDepot},
	)

	cacheDedupedRequests = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_singleflight_deduped_total",
			Help: "Cache miss requests coalesced by singleflight (upstream fetch avoided).",
		},
		[]string{LabelDepot},
	)

	cacheCopyDuration = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Name:    "lancache_copy_duration_seconds",
			Help:    "Duration of copying the upstream response to disk during a cache miss.",
			Buckets: prometheus.DefBuckets,
		},
	)

	cacheFinalizeDuration = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Name:    "lancache_finalize_duration_seconds",
			Help:    "Duration of closing and renaming the downloaded file into the cache.",
			Buckets: prometheus.DefBuckets,
		},
	)
)

// record counts what the cache did for a request to depot.
func record(depot string, res cache.Result) {
	switch res.Status {
	case cache.Hit:
		cacheHits.WithLabelValues(depot).Inc()
		cacheHitBytes.WithLabelValues(depot).Add(float64(res.Bytes))
	case cache.Miss:
		cacheMisses.WithLabelValues(depot).Inc()
		cacheMissBytes.WithLabelValues(depot).Add(float64(res.Bytes))

		// The download may have failed before it had anything to write.
		if res.Copy > 0 {
			cacheCopyDuration.Observe(res.Copy.Seconds())
			cacheFinalizeDuration.Observe(res.Finalize.Seconds())
		}
	case cache.Coalesced:
		cacheMisses.WithLabelValues(depot).Inc()
		cacheDedupedRequests.WithLabelValues(depot).Inc()
	case cache.Unknown:
		// Nothing happened that we know how to count.
	}
}
