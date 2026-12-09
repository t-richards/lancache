//go:build prod

package server

// DebugListeners returns nothing in production builds.
func DebugListeners() []Listener {
	return nil
}
