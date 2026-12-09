package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/t-richards/lancache/internal/config"
)

func writeConfig(t *testing.T, contents string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "lancache.toml")

	err := os.WriteFile(path, []byte(contents), 0600)
	if err != nil {
		t.Fatalf("write config: %v", err)
	}

	return path
}

func TestLoad(t *testing.T) {
	t.Setenv("BYPASS_CACHE", "")

	cfg, err := config.Load(writeConfig(t, "[steam]\ndepots = [30, 10, 20]\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if want := []uint32{10, 20, 30}; !slices.Equal(cfg.Steam.Depots, want) {
		t.Errorf("depots = %v, want them sorted: %v", cfg.Steam.Depots, want)
	}

	if cfg.Steam.CacheAll || cfg.BypassCache {
		t.Errorf("cache_all = %v, bypass = %v; want both off by default", cfg.Steam.CacheAll, cfg.BypassCache)
	}

	if cfg.CacheDir != "storage" || cfg.CacheAddr != ":80" || cfg.MetricsAddr != ":9090" {
		t.Errorf("defaults = %q, %q, %q", cfg.CacheDir, cfg.CacheAddr, cfg.MetricsAddr)
	}
}

func TestLoadReadsBypassFromEnvironment(t *testing.T) {
	t.Setenv("BYPASS_CACHE", "TRUE")

	cfg, err := config.Load(writeConfig(t, "[steam]\ncache_all = true\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !cfg.BypassCache {
		t.Error("BypassCache = false with BYPASS_CACHE set")
	}

	if cfg.ShouldCache("10") {
		t.Error("ShouldCache = true while bypassing the cache")
	}
}

func TestLoadRejectsBadConfig(t *testing.T) {
	t.Parallel()

	_, err := config.Load(writeConfig(t, "[steam\n"))
	if !errors.Is(err, config.ErrConfigDecode) {
		t.Errorf("Load of a malformed file = %v, want ErrConfigDecode", err)
	}

	_, err = config.Load(filepath.Join(t.TempDir(), "missing.toml"))
	if !errors.Is(err, config.ErrConfigDecode) {
		t.Errorf("Load of a missing file = %v, want ErrConfigDecode", err)
	}
}

func TestShouldCache(t *testing.T) {
	t.Parallel()

	listed := config.SteamConfig{Depots: []uint32{10, 20, 30}}
	all := config.SteamConfig{CacheAll: true}

	tests := []struct {
		name  string
		cfg   config.Config
		depot string
		want  bool
	}{
		{"listed depot", config.Config{Steam: listed}, "20", true},
		{"unlisted depot", config.Config{Steam: listed}, "25", false},
		{"not a depot ID", config.Config{Steam: listed}, "twenty", false},
		{"depot ID out of range", config.Config{Steam: listed}, "4294967306", false},
		{"cache all", config.Config{Steam: all}, "25", true},
		{"cache all, not a depot ID", config.Config{Steam: all}, "twenty", true},
		{"bypass, listed depot", config.Config{Steam: listed, BypassCache: true}, "20", false},
		{"bypass, cache all", config.Config{Steam: all, BypassCache: true}, "20", false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			if got := test.cfg.ShouldCache(test.depot); got != test.want {
				t.Errorf("ShouldCache(%q) = %v, want %v", test.depot, got, test.want)
			}
		})
	}
}
