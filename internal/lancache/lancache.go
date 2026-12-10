// Package lancache implements a LAN caching proxy for Steam depot content.
package lancache

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
)

const (
	configPath  = "lancache.toml"
	cacheDir    = "storage"
	cacheAddr   = ":80"
	metricsAddr = ":9090"
)

type config struct {
	Depots      []uint32 `toml:"depots"` // From steamtypes.h
	CacheAll    bool     `toml:"cache_all"`
	BypassCache bool     `toml:"-"`
}

func loadConfig(path string) (*config, error) {
	var raw struct {
		Steam config `toml:"steam"`
	}
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}

	raw.Steam.BypassCache = strings.EqualFold(os.Getenv("BYPASS_CACHE"), "true")
	slices.Sort(raw.Steam.Depots)

	return &raw.Steam, nil
}

// shouldCache reports whether requests for depot should be cached.
// Binary search beats a map lookup up to ~250 depots; use CacheAll beyond that.
func (c *config) shouldCache(depot string) bool {
	if c.BypassCache {
		return false
	}

	if c.CacheAll {
		return true
	}

	id, err := strconv.ParseUint(depot, 10, 32)
	if err != nil {
		return false
	}

	_, found := slices.BinarySearch(c.Depots, uint32(id))

	return found
}

// Run initializes logging, loads configuration, and serves requests until interrupted.
func Run() {
	opts := &slog.HandlerOptions{ReplaceAttr: noTimestamps}
	if strings.EqualFold(os.Getenv("APP_ENV"), "production") {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, opts)))
	} else {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, opts)))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx)

	stop()

	if err != nil {
		slog.Error("lancache exited", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	switch {
	case cfg.BypassCache:
		slog.Info("bypassing cache")
	case cfg.CacheAll:
		slog.Info("caching all depots")
	default:
		slog.Info("caching depots", "depots", cfg.Depots)
	}

	files, err := newCache(cacheDir, nil)
	if err != nil {
		return fmt.Errorf("open cache: %w", err)
	}

	listeners := append(
		[]listener{
			{name: "lancache", addr: cacheAddr, handler: routes(files, cfg)},
			{name: "metrics", addr: metricsAddr, handler: metricsRoutes()},
		},
		debugListeners()...,
	)

	return runServers(ctx, listeners...)
}

func noTimestamps(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return a
}
