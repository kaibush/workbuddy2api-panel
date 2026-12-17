package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/scheduler"
	"github.com/misakano7545/workbuddy2api-panel/internal/server"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

func TestRestrictionConfigDefaultsAndExplicitZero(t *testing.T) {
	c, err := ParseConfig([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	p := restrictionPolicyOf(c)
	if c.Upstream.RestrictionHoldSeconds != 1800 || p.WaveWindow != 15*time.Minute || p.WaveMin != 2 || p.WaveDiv != 10 ||
		p.DisableWaveScale || p.HoldBase != 30*time.Second || p.HoldMax != 10*time.Minute || p.CalmReset != 30*time.Minute || p.DisableCalmReset {
		t.Fatalf("defaults changed: %+v", p)
	}
	c, err = ParseConfig([]byte(`{"upstream":{"restriction_hold_seconds":0,"restriction_wave_div":0,"restriction_calm_reset_seconds":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	p = restrictionPolicyOf(c)
	if c.Upstream.RestrictionHoldSeconds != 0 || !p.DisableWaveScale || !p.DisableCalmReset {
		t.Fatalf("explicit zeros lost: %+v", p)
	}
}

func TestRestrictionConfigCustomPolicy(t *testing.T) {
	c, err := ParseConfig([]byte(`{"upstream":{"restriction_wave_min":3,"restriction_wave_div":0,"restriction_hold_base_seconds":300,"restriction_hold_max_seconds":1800}}`))
	if err != nil {
		t.Fatal(err)
	}
	p := restrictionPolicyOf(c)
	if p.WaveMin != 3 || !p.DisableWaveScale || p.HoldBase != 5*time.Minute || p.HoldMax != 30*time.Minute {
		t.Fatalf("custom policy not wired: %+v", p)
	}
}

func TestRestrictionConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		field string
		value int64
	}{
		{"restriction_hold_seconds", -1},
		{"restriction_wave_window_seconds", 0},
		{"restriction_wave_window_seconds", -1},
		{"restriction_wave_min", 0},
		{"restriction_wave_div", -1},
		{"restriction_hold_base_seconds", 0},
		{"restriction_hold_max_seconds", 0},
		{"restriction_calm_reset_seconds", -1},
		{"restriction_hold_seconds", 9223372037},
		{"restriction_wave_window_seconds", 9223372037},
		{"restriction_hold_base_seconds", 9223372037},
		{"restriction_hold_max_seconds", 9223372037},
		{"restriction_calm_reset_seconds", 9223372037},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.field, tc.value), func(t *testing.T) {
			_, err := ParseConfig([]byte(fmt.Sprintf(`{"upstream":{%q:%d}}`, tc.field, tc.value)))
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("expected validation error for %s, got %v", tc.field, err)
			}
		})
	}
	if _, err := ParseConfig([]byte(`{"upstream":{"restriction_hold_base_seconds":300,"restriction_hold_max_seconds":299}}`)); err == nil {
		t.Fatal("base > max must fail")
	}
}

func TestRestrictionEnvironmentOverrides(t *testing.T) {
	c := Default()
	for _, field := range c.restrictionEnvFields() {
		t.Setenv(field.env, "")
	}
	for _, field := range c.restrictionEnvFields() {
		t.Run(field.path, func(t *testing.T) {
			cfg := Default()
			t.Setenv(field.env, "42")
			applyEnv(cfg)
			for _, f := range cfg.restrictionEnvFields() {
				if f.path == field.path && *f.value != 42 {
					t.Fatalf("override lost: %s = %d", f.path, *f.value)
				}
			}
			if !slices.Contains(cfg.EnvironmentManagedFields(), field.path) {
				t.Fatalf("environment-managed field missing: %s", field.path)
			}
			t.Setenv(field.env, "invalid")
			if slices.Contains(cfg.EnvironmentManagedFields(), field.path) {
				t.Fatal("unparseable environment value should not be managed")
			}
		})
	}
	t.Setenv("WB2A_RESTRICTION_WAVE_DIV", "0")
	t.Setenv("WB2A_RESTRICTION_WAVE_MIN", "3")
	applyEnv(c)
	if !restrictionPolicyOf(c).DisableWaveScale || c.Upstream.RestrictionWaveMin != 3 {
		t.Fatal("zero override must disable scaling")
	}
	t.Setenv("WB2A_RESTRICTION_WAVE_MIN", "-1")
	applyEnv(c)
	if err := c.normalize(); err == nil {
		t.Fatal("negative environment override must fail validation")
	}
}

func TestRestrictionChangesApplyWithoutRestart(t *testing.T) {
	current, next := Default(), Default()
	for _, field := range next.restrictionEnvFields() {
		*field.value = *field.value + 1
	}
	if got := restartRequiredFields(current, next); len(got) != 0 {
		t.Fatalf("restriction fields must be hot-applied: %v", got)
	}
}

func TestSaveConfigHotAppliesRestrictionPolicy(t *testing.T) {
	cfg := Default()
	if err := cfg.normalize(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(cfg)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	live := livecfg.New(livecfg.Snapshot{})
	p := pool.New("")
	defer p.Close()
	up := upstream.New()
	sch := scheduler.New(scheduler.Config{Pool: p, Upstream: up})
	gw := server.NewHandler(server.Config{Pool: p, Upstream: up, RestrictionHold: 30 * time.Minute, RestrictionPolicy: restrictionPolicyOf(cfg)})
	fields, err := saveConfig([]byte(`{"upstream":{"restriction_hold_seconds":1800,"restriction_wave_window_seconds":900,"restriction_wave_min":3,"restriction_wave_div":0,"restriction_hold_base_seconds":300,"restriction_hold_max_seconds":1800,"restriction_calm_reset_seconds":1800}}`), path, live, p, up, sch, gw, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	status := gw.RestrictionStatus()
	if len(fields) != 0 || status.WaveMin != 3 || status.WaveDiv != 0 || status.HoldBaseSeconds != 300 || status.HoldMaxSeconds != 1800 {
		t.Fatalf("restart=%v status=%+v", fields, status)
	}
}
