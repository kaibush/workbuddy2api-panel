package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/server"
)

func applyRestrictionDefaults(c *Config) {
	c.Upstream.RestrictionWaveWindowSeconds = 900
	c.Upstream.RestrictionWaveMin = 2
	c.Upstream.RestrictionWaveDiv = 10
	c.Upstream.RestrictionHoldBaseSeconds = 30
	c.Upstream.RestrictionHoldMaxSeconds = 600
	c.Upstream.RestrictionCalmResetSeconds = 1800
}

type restrictionEnvField struct {
	env, path string
	value     *int
}

func (c *Config) restrictionEnvFields() []restrictionEnvField {
	u := &c.Upstream
	return []restrictionEnvField{
		{"WB2A_RESTRICTION_HOLD_SECONDS", "upstream.restriction_hold_seconds", &u.RestrictionHoldSeconds},
		{"WB2A_RESTRICTION_WAVE_WINDOW_SECONDS", "upstream.restriction_wave_window_seconds", &u.RestrictionWaveWindowSeconds},
		{"WB2A_RESTRICTION_WAVE_MIN", "upstream.restriction_wave_min", &u.RestrictionWaveMin},
		{"WB2A_RESTRICTION_WAVE_DIV", "upstream.restriction_wave_div", &u.RestrictionWaveDiv},
		{"WB2A_RESTRICTION_HOLD_BASE_SECONDS", "upstream.restriction_hold_base_seconds", &u.RestrictionHoldBaseSeconds},
		{"WB2A_RESTRICTION_HOLD_MAX_SECONDS", "upstream.restriction_hold_max_seconds", &u.RestrictionHoldMaxSeconds},
		{"WB2A_RESTRICTION_CALM_RESET_SECONDS", "upstream.restriction_calm_reset_seconds", &u.RestrictionCalmResetSeconds},
	}
}

// 与其它 WB2A_* 整数配置一致：不可解析的环境变量忽略，范围错误由 normalize 拒绝。
func applyRestrictionEnv(c *Config) {
	for _, field := range c.restrictionEnvFields() {
		if n, err := strconv.Atoi(os.Getenv(field.env)); err == nil {
			*field.value = n
		}
	}
}

func (c *Config) restrictionEnvironmentManagedFields() []string {
	var fields []string
	for _, field := range c.restrictionEnvFields() {
		if _, err := strconv.Atoi(os.Getenv(field.env)); err == nil {
			fields = append(fields, field.path)
		}
	}
	return fields
}

func (c *Config) validateRestrictionPolicy() error {
	u := &c.Upstream
	// 转为 time.Duration 前检查溢出；不能把极大秒数静默变成负时长。
	const maxSeconds = int64(1<<63-1) / int64(time.Second)
	for _, field := range []struct {
		name       string
		value, min int
	}{
		{"restriction_hold_seconds", u.RestrictionHoldSeconds, 0},
		{"restriction_wave_window_seconds", u.RestrictionWaveWindowSeconds, 1},
		{"restriction_hold_base_seconds", u.RestrictionHoldBaseSeconds, 1},
		{"restriction_hold_max_seconds", u.RestrictionHoldMaxSeconds, 1},
		{"restriction_calm_reset_seconds", u.RestrictionCalmResetSeconds, 0},
	} {
		if field.value < field.min || int64(field.value) > maxSeconds {
			return fmt.Errorf("upstream.%s: %d 超出允许范围 %d–%d", field.name, field.value, field.min, maxSeconds)
		}
	}
	if u.RestrictionWaveMin < 1 {
		return fmt.Errorf("upstream.restriction_wave_min: 必须 >= 1")
	}
	if u.RestrictionWaveDiv < 0 {
		return fmt.Errorf("upstream.restriction_wave_div: 必须 >= 0（0 = 关闭缩放）")
	}
	if u.RestrictionHoldMaxSeconds < u.RestrictionHoldBaseSeconds {
		return fmt.Errorf("upstream.restriction_hold_max_seconds: 不得小于 restriction_hold_base_seconds")
	}
	return nil
}

func restrictionPolicyOf(c *Config) server.RestrictionPolicy {
	u := &c.Upstream
	return server.RestrictionPolicy{
		WaveWindow:       time.Duration(u.RestrictionWaveWindowSeconds) * time.Second,
		WaveMin:          u.RestrictionWaveMin,
		WaveDiv:          u.RestrictionWaveDiv,
		DisableWaveScale: u.RestrictionWaveDiv == 0,
		HoldBase:         time.Duration(u.RestrictionHoldBaseSeconds) * time.Second,
		HoldMax:          time.Duration(u.RestrictionHoldMaxSeconds) * time.Second,
		CalmReset:        time.Duration(u.RestrictionCalmResetSeconds) * time.Second,
		DisableCalmReset: u.RestrictionCalmResetSeconds == 0,
	}
}
