package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/scheduler"
	"github.com/misakano7545/workbuddy2api-panel/internal/server"
	"github.com/misakano7545/workbuddy2api-panel/internal/session"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

func TestSessionBalanceConfigDefaultsAndValidation(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{}`))
	if err != nil {
		t.Fatalf("ParseConfig default failed: %v", err)
	}
	if cfg.Pool.SelectionStrategy != "weighted" {
		t.Fatalf("default selection_strategy = %q, want weighted", cfg.Pool.SelectionStrategy)
	}
	if cfg.SessionSticky.AssignStrategy != "hash" {
		t.Fatalf("default assign_strategy = %q, want hash", cfg.SessionSticky.AssignStrategy)
	}
	if cfg.SessionActiveWindow != 5*time.Minute {
		t.Fatalf("default active_window = %s, want 5m", cfg.SessionActiveWindow)
	}
	if cfg.SessionSticky.SoftCapRatio != 0 {
		t.Fatalf("default soft_cap_ratio = %v, want 0", cfg.SessionSticky.SoftCapRatio)
	}

	if _, err := ParseConfig([]byte(`{"session_sticky":{"assign_strategy":"bad"}}`)); err == nil {
		t.Fatal("expected invalid assign_strategy error")
	}
	if _, err := ParseConfig([]byte(`{"session_sticky":{"ttl":"5m","active_window":"10m"}}`)); err == nil {
		t.Fatal("expected active_window > ttl error")
	}
	if _, err := ParseConfig([]byte(`{"session_sticky":{"soft_cap_ratio":0.5}}`)); err == nil {
		t.Fatal("expected soft_cap_ratio in (0,1) error")
	}
}

func TestSessionBalanceEnvAndHotApply(t *testing.T) {
	t.Setenv("WB2A_SELECTION_STRATEGY", "least_loaded")
	t.Setenv("WB2A_SESSION_TTL", "10m")
	t.Setenv("WB2A_SESSION_ASSIGN_STRATEGY", "least_loaded")
	t.Setenv("WB2A_SESSION_ACTIVE_WINDOW", "4m")
	t.Setenv("WB2A_SESSION_SOFT_CAP_RATIO", "1.8")

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Pool.SelectionStrategy != "least_loaded" || cfg.SessionTTL != 10*time.Minute ||
		cfg.SessionSticky.AssignStrategy != "least_loaded" || cfg.SessionActiveWindow != 4*time.Minute ||
		cfg.SessionSticky.SoftCapRatio != 1.8 {
		t.Fatalf("unexpected env parsed config: %+v", cfg.SessionSticky)
	}
	managed := cfg.EnvironmentManagedFields()
	for _, want := range []string{
		"pool.selection_strategy",
		"session_sticky.ttl",
		"session_sticky.assign_strategy",
		"session_sticky.active_window",
		"session_sticky.soft_cap_ratio",
	} {
		if !slices.Contains(managed, want) {
			t.Fatalf("missing env managed field %s in %v", want, managed)
		}
	}
}

func TestSaveConfigHotAppliesSessionBalanceWithoutRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	live := livecfg.New(livecfg.Snapshot{APIKey: cfg.APIKey})
	p := pool.New("")
	up := upstream.New()
	sch := scheduler.New(scheduler.Config{Pool: p, Upstream: up})
	sessRouter := session.New(session.Config{
		TTL:          cfg.SessionTTL,
		Available:    p.AvailableUIDs,
		LoadForModel: realmAwareLoadForModel(p, nil),
	})
	gw := server.NewHandler(server.Config{Pool: p, Upstream: up, Session: sessRouter})

	raw := []byte(`{"pool":{"selection_strategy":"least_loaded","prefer_expiring":false},"session_sticky":{"ttl":"10m","assign_strategy":"least_loaded","active_window":"5m","soft_cap_ratio":1.8}}`)
	restartFields, err := saveConfig(raw, path, live, p, up, sch, gw, nil, cfg)
	if err != nil {
		t.Fatalf("saveConfig failed: %v", err)
	}
	if len(restartFields) != 0 {
		t.Fatalf("expected zero restart-required fields, got %v", restartFields)
	}
	if p.Strategy() != pool.StrategyLeastLoaded {
		t.Fatalf("pool strategy = %q, want least_loaded", p.Strategy())
	}
}
