//go:build !prod

package server

import (
	"net/http"

	_ "net/http/pprof" //nolint:gosec
)

const (
	pprofAddr = "localhost:6060"
)

// DebugListeners returns a pprof server on localhost:6060.
// This is only enabled in non-production builds.
func DebugListeners() []Listener {
	return []Listener{
		// The pprof import registers its handlers on the default mux.
		{Name: "pprof", Addr: pprofAddr, Handler: http.DefaultServeMux},
	}
}
