// Package app wires the application's parts together and runs them.
package app

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	"github.com/t-richards/lancache/internal/cache"
	"github.com/t-richards/lancache/internal/config"
	"github.com/t-richards/lancache/internal/server"
)

const configPath = "lancache.toml"

// Run builds the application and serves requests until ctx is done.
func Run(ctx context.Context) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	logConfig(cfg)

	store, err := cache.NewStore(cfg.CacheDir)
	if err != nil {
		return fmt.Errorf("open cache: %w", err)
	}

	transport, err := cache.NewTransport()
	if err != nil {
		return fmt.Errorf("set up upstream transport: %w", err)
	}

	files := cache.New(store, cache.NewUpstream(transport))

	listeners := append(
		[]server.Listener{
			{Name: "lancache", Addr: cfg.CacheAddr, Handler: server.Routes(files, cfg)},
			{Name: "metrics", Addr: cfg.MetricsAddr, Handler: server.MetricsRoutes()},
		},
		server.DebugListeners()...,
	)

	return server.Run(ctx, listeners...)
}

func logConfig(cfg *config.Config) {
	switch {
	case cfg.BypassCache:
		log.Info().Msg("bypassing cache")
	case cfg.Steam.CacheAll:
		log.Info().Msg("caching all depots")
	default:
		log.Info().Uints32("depots", cfg.Steam.Depots).Msg("caching depots")
	}
}
