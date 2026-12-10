//go:build !prod

package lancache

import (
	"net/http"
	_ "net/http/pprof" //nolint:gosec
)

func debugListeners() []listener {
	return []listener{{name: "pprof", addr: "localhost:6060", handler: http.DefaultServeMux}}
}
