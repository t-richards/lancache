package lancache

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Metric labels.
const (
	labelDepot = "depot"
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
		[]string{labelDepot},
	)

	cacheHits = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_hits_total",
			Help: "The total number of cache hits.",
		},
		[]string{labelDepot},
	)

	cacheHitBytes = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_hit_bytes_total",
			Help: "The total number of bytes served from the cache.",
		},
		[]string{labelDepot},
	)

	cacheMisses = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_misses_total",
			Help: "The total number of cache misses.",
		},
		[]string{labelDepot},
	)

	cacheMissBytes = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_miss_bytes_total",
			Help: "The total number of bytes fetched from the upstream server.",
		},
		[]string{labelDepot},
	)

	cacheSkips = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_cache_skips_total",
			Help: "The total number of cache skips.",
		},
		[]string{labelDepot},
	)

	cacheDedupedRequests = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "lancache_singleflight_deduped_total",
			Help: "Cache miss requests coalesced by singleflight (upstream fetch avoided).",
		},
		[]string{labelDepot},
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
func record(depot string, res cacheResult) {
	switch res.status {
	case statusHit:
		cacheHits.WithLabelValues(depot).Inc()
		cacheHitBytes.WithLabelValues(depot).Add(float64(res.bytes))
	case statusMiss:
		cacheMisses.WithLabelValues(depot).Inc()
		cacheMissBytes.WithLabelValues(depot).Add(float64(res.bytes))
	case statusCoalesced:
		cacheMisses.WithLabelValues(depot).Inc()
		cacheDedupedRequests.WithLabelValues(depot).Inc()
	}
}
