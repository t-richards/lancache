// Package config resolves everything the application needs to know to run,
// once, at startup.
package config

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/BurntSushi/toml"

	"github.com/t-richards/lancache/internal/env"
)

var (
	// ErrConfigDecode is returned when the config file cannot be decoded.
	ErrConfigDecode = errors.New("decode config")
)

// Config is the application's whole configuration: the config file, plus the
// settings that come from the environment or aren't configurable at all.
type Config struct {
	Steam SteamConfig `toml:"steam"`

	// CacheDir is the directory where cached files are stored.
	CacheDir string `toml:"-"`
	// CacheAddr is the address the cache server listens on.
	CacheAddr string `toml:"-"`
	// MetricsAddr is the address the prometheus metrics server listens on.
	MetricsAddr string `toml:"-"`
	// BypassCache sends every request upstream, for troubleshooting.
	BypassCache bool `toml:"-"`
}

// SteamConfig provides Steam-specific configuration options.
type SteamConfig struct {
	Depots   []uint32 `toml:"depots"` // From steamtypes.h
	CacheAll bool     `toml:"cache_all"`
}

// Load reads and decodes the config file at path, and fills in the rest from
// the environment and the defaults.
func Load(path string) (*Config, error) {
	config := &Config{
		CacheDir:    "storage",
		CacheAddr:   ":80",
		MetricsAddr: ":9090",
		BypassCache: env.BypassCache(),
	}

	_, err := toml.DecodeFile(path, config)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfigDecode, err)
	}

	slices.Sort(config.Steam.Depots)

	return config, nil
}

// ShouldCache checks if requests for a depot are cached, rather than sent
// straight to the upstream server.
func (c *Config) ShouldCache(depot string) bool {
	if c.BypassCache {
		return false
	}

	return c.Steam.CacheAll || c.HasDepot(depot)
}

// HasDepot checks if a depot is in the list of depots to cache.
//
// Binary search performance is superior to a map lookup until ~250 elements;
// if you're caching more games than that, consider using the CacheAll option.
func (c *Config) HasDepot(depot string) bool {
	intDepot, err := strconv.ParseUint(depot, 10, 32)
	if err != nil {
		return false
	}

	uintDepot := uint32(intDepot)
	_, found := slices.BinarySearch(c.Steam.Depots, uintDepot)

	return found
}
