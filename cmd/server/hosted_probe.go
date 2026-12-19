package main

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/server"
)

// hostedProbeConfig 托管工具（web_search / image_generation）探测轮的保护配置，热生效。
// web_search 的总开关对齐上游 features.hosted_web_search_enabled。
// 把 timeout_seconds 设为 0、effort 留空、early_stop 设为 false 即回到上游原版行为。
type hostedProbeConfig struct {
	TimeoutSeconds int    `json:"timeout_seconds"`
	Effort         string `json:"effort"`
	EarlyStop      bool   `json:"early_stop"`
}

const hostedProbeTimeoutMax = 600

func defaultHostedProbe() hostedProbeConfig {
	return hostedProbeConfig{TimeoutSeconds: 20, Effort: "low", EarlyStop: true}
}

// migrateLegacyHostedWebSearch 兼容旧 fork 配置：若文件未显式设置
// features.hosted_web_search_enabled，但保留了旧的 hosted_probe.web_search_enabled=false，
// 则同步映射到上游开关，避免升级后静默重新开启托管 web_search。
func migrateLegacyHostedWebSearch(raw []byte, cfg *Config) {
	if cfg == nil || len(raw) == 0 {
		return
	}
	var legacy struct {
		Features struct {
			HostedWebSearchEnabled *bool `json:"hosted_web_search_enabled"`
		} `json:"features"`
		HostedProbe struct {
			WebSearchEnabled *bool `json:"web_search_enabled"`
		} `json:"hosted_probe"`
	}
	if json.Unmarshal(raw, &legacy) != nil {
		return
	}
	if legacy.Features.HostedWebSearchEnabled == nil &&
		legacy.HostedProbe.WebSearchEnabled != nil &&
		!*legacy.HostedProbe.WebSearchEnabled {
		cfg.Features.HostedWebSearchEnabled = false
	}
}

func (c *Config) validateHostedProbe() error {
	probe := &c.HostedProbe
	if probe.TimeoutSeconds < 0 || probe.TimeoutSeconds > hostedProbeTimeoutMax {
		return fmt.Errorf("hosted_probe.timeout_seconds: %d 超出范围（0 = 不限，最大 %d）", probe.TimeoutSeconds, hostedProbeTimeoutMax)
	}
	probe.Effort = strings.ToLower(strings.TrimSpace(probe.Effort))
	switch probe.Effort {
	case "", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		return fmt.Errorf("hosted_probe.effort: 不支持的值 %q（可选 minimal / low / medium / high / xhigh / max，留空 = 沿用请求档位）", probe.Effort)
	}
	return nil
}

func hostedProbePolicyOf(c *Config) server.HostedProbePolicy {
	if c == nil {
		return server.HostedProbePolicy{}
	}
	return server.HostedProbePolicy{
		Timeout:   time.Duration(c.HostedProbe.TimeoutSeconds) * time.Second,
		Effort:    c.HostedProbe.Effort,
		EarlyStop: c.HostedProbe.EarlyStop,
	}
}

func applyHostedProbePolicy(c *Config) {
	server.SetHostedProbePolicy(hostedProbePolicyOf(c))
	if c != nil {
		log.Printf("[server] hosted probe policy: timeout=%ds effort=%q early_stop=%t",
			c.HostedProbe.TimeoutSeconds, c.HostedProbe.Effort, c.HostedProbe.EarlyStop)
	}
}
