// Package main is the primary entrypoint for the app.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/t-richards/lancache/internal/app"
	"github.com/t-richards/lancache/internal/env"
)

func main() {
	if !env.Production() {
		// Use pretty logging in development.
		log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr})
	}

	// Stop gracefully on SIGINT or SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)

	err := app.Run(ctx)

	stop()

	if err != nil {
		log.Fatal().Err(err).Msg("lancache exited")
	}
}
