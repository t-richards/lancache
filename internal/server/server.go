// Package server is the application's HTTP side: the listeners it runs, and
// the handlers behind them.
package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
)

// Timeout for server shutdown.
const shutdownTimeout = 5 * time.Second

// Timeout for reading headers on requests.
const readHeaderTimeout = 10 * time.Second

// Listener is one HTTP server for Run to run.
type Listener struct {
	Name    string // For logs: the "lancache" server, the "metrics" server.
	Addr    string
	Handler http.Handler
}

// Run serves every listener until ctx is done or one of them fails, then
// shuts them all down gracefully. It returns the failure, if there was one.
func Run(ctx context.Context, listeners ...Listener) error {
	group, ctx := errgroup.WithContext(ctx)

	for _, listener := range listeners {
		server := &http.Server{
			Addr:              listener.Addr,
			Handler:           listener.Handler,
			ReadHeaderTimeout: readHeaderTimeout,
		}

		group.Go(func() error {
			return listener.serve(server)
		})

		group.Go(func() error {
			<-ctx.Done()
			listener.shutdown(ctx, server)

			return nil
		})
	}

	group.Go(func() error {
		<-ctx.Done()
		log.Info().Str("reason", context.Cause(ctx).Error()).Msg("shutting down")

		return nil
	})

	return group.Wait()
}

func (l Listener) serve(server *http.Server) error {
	log.Info().Str("addr", l.Addr).Msgf("running %s server", l.Name)

	err := server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}

	return fmt.Errorf("%s server: %w", l.Name, err)
}

func (l Listener) shutdown(ctx context.Context, server *http.Server) {
	// ctx is already done; it's only here for its values.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	err := server.Shutdown(ctx)
	if err != nil {
		log.Error().Err(err).Msgf("forced shutdown of %s server", l.Name)
	}

	log.Info().Msgf("stopped %s server", l.Name)
}
