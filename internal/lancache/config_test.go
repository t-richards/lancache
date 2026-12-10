package lancache

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "lancache.toml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	return path
}

func TestLoadConfig(t *testing.T) {
	t.Setenv("BYPASS_CACHE", "")

	cfg, err := loadConfig(writeConfig(t, "[steam]\ndepots = [30, 10, 20]\n"))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}

	if want := []uint32{10, 20, 30}; !slices.Equal(cfg.Depots, want) || cfg.CacheAll || cfg.BypassCache {
		t.Errorf("got %+v, want sorted depots %v with flags off", cfg, want)
	}

	for _, path := range []string{writeConfig(t, "[steam\n"), filepath.Join(t.TempDir(), "missing.toml")} {
		if _, err := loadConfig(path); err == nil {
			t.Errorf("loadConfig(%q) succeeded, want error", path)
		}
	}
}

func TestLoadConfigBypassEnv(t *testing.T) {
	t.Setenv("BYPASS_CACHE", "TRUE")

	cfg, err := loadConfig(writeConfig(t, "[steam]\ncache_all = true\n"))
	if err != nil || !cfg.BypassCache || cfg.shouldCache("10") {
		t.Errorf("loadConfig with BYPASS_CACHE = %+v, %v; want bypass active", cfg, err)
	}
}

func TestShouldCache(t *testing.T) {
	t.Parallel()

	depots := []uint32{10, 20, 30}

	for _, tc := range []struct {
		cfg   config
		depot string
		want  bool
	}{
		{config{Depots: depots}, "20", true},
		{config{Depots: depots}, "25", false},
		{config{Depots: depots}, "twenty", false},
		{config{Depots: depots}, "4294967306", false},
		{config{CacheAll: true}, "25", true},
		{config{CacheAll: true}, "twenty", true},
		{config{Depots: depots, BypassCache: true}, "20", false},
		{config{CacheAll: true, BypassCache: true}, "20", false},
	} {
		if got := tc.cfg.shouldCache(tc.depot); got != tc.want {
			t.Errorf("%+v.shouldCache(%q) = %v, want %v", tc.cfg, tc.depot, got, tc.want)
		}
	}
}
