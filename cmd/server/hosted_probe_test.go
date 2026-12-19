package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/scheduler"
	"github.com/misakano7545/workbuddy2api-panel/internal/server"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

func TestHostedProbeDefaults(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HostedProbe != defaultHostedProbe() {
		t.Fatalf("defaults = %+v", cfg.HostedProbe)
	}
	policy := hostedProbePolicyOf(cfg)
	want := server.HostedProbePolicy{Timeout: 20 * time.Second, Effort: "low", EarlyStop: true}
	if policy != want {
		t.Fatalf("policy = %+v, want %+v", policy, want)
	}
}

func TestHostedProbePartialKeepsOtherDefaults(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{"hosted_probe":{"effort":" HIGH "}}`))
	if err != nil {
		t.Fatal(err)
	}
	probe := cfg.HostedProbe
	if probe.Effort != "high" || probe.TimeoutSeconds != 20 || !probe.EarlyStop {
		t.Fatalf("partial = %+v", probe)
	}
}

func TestLegacyHostedProbeWebSearchMigratesToUpstreamFeature(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{"hosted_probe":{"web_search_enabled":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Features.HostedWebSearchEnabled {
		t.Fatal("旧配置 hosted_probe.web_search_enabled=false 应映射到 features.hosted_web_search_enabled=false")
	}

	explicit, err := ParseConfig([]byte(`{"features":{"hosted_web_search_enabled":true},"hosted_probe":{"web_search_enabled":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !explicit.Features.HostedWebSearchEnabled {
		t.Fatal("显式配置的 features.hosted_web_search_enabled=true 应优先于旧字段")
	}
}

func TestHostedProbeUpstreamOriginalBehaviour(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{"hosted_probe":{"timeout_seconds":0,"effort":"","early_stop":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	if policy := hostedProbePolicyOf(cfg); policy != (server.HostedProbePolicy{}) {
		t.Fatalf("原版配置应得到零值策略: %+v", policy)
	}
}

func TestHostedProbeValidation(t *testing.T) {
	for name, raw := range map[string]string{
		"负超时":  `{"hosted_probe":{"timeout_seconds":-1}}`,
		"超时过大": `{"hosted_probe":{"timeout_seconds":601}}`,
		"非法档位": `{"hosted_probe":{"effort":"turbo"}}`,
	} {
		if _, err := ParseConfig([]byte(raw)); err == nil || !strings.Contains(err.Error(), "hosted_probe.") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestSaveConfigHotAppliesHostedProbeWithoutRestart(t *testing.T) {
	t.Cleanup(func() { server.SetHostedProbePolicy(server.HostedProbePolicy{}) })
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	live := livecfg.New(livecfg.Snapshot{APIKey: cfg.APIKey})
	accounts := pool.New("")
	client := upstream.New()
	sched := scheduler.New(scheduler.Config{Pool: accounts, Upstream: client})
	gateway := server.NewHandler(server.Config{Pool: accounts, Upstream: client})

	raw := []byte(`{"hosted_probe":{"timeout_seconds":45,"effort":"medium","early_stop":false}}`)
	restartFields, err := saveConfig(raw, path, live, accounts, client, sched, gateway, nil, cfg)
	if err != nil {
		t.Fatalf("saveConfig failed: %v", err)
	}
	if len(restartFields) != 0 {
		t.Fatalf("hosted_probe 应热生效，却要求重启: %v", restartFields)
	}
	saved, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := hostedProbeConfig{TimeoutSeconds: 45, Effort: "medium", EarlyStop: false}
	if saved.HostedProbe != want {
		t.Fatalf("saved = %+v, want %+v", saved.HostedProbe, want)
	}
}

func TestConfigExampleDeclaresHostedProbe(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HostedProbe != defaultHostedProbe() {
		t.Fatalf("example hosted_probe = %+v", cfg.HostedProbe)
	}
}
