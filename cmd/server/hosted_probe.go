package main

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/server"
)

// hostedProbeConfig 托管工具（web_search / image_generation）探测轮的保护配置，热生效。
// 把 timeout_seconds 设为 0、effort 留空、early_stop 设为 false 即回到上游原版行为。
type hostedProbeConfig struct {
	WebSearchEnabled bool   `json:"web_search_enabled"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
	Effort           string `json:"effort"`
	EarlyStop        bool   `json:"early_stop"`
}

const hostedProbeTimeoutMax = 600

func defaultHostedProbe() hostedProbeConfig {
	return hostedProbeConfig{WebSearchEnabled: true, TimeoutSeconds: 20, Effort: "low", EarlyStop: true}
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
		WebSearchDisabled: !c.HostedProbe.WebSearchEnabled,
		Timeout:           time.Duration(c.HostedProbe.TimeoutSeconds) * time.Second,
		Effort:            c.HostedProbe.Effort,
		EarlyStop:         c.HostedProbe.EarlyStop,
	}
}

func applyHostedProbePolicy(c *Config) {
	server.SetHostedProbePolicy(hostedProbePolicyOf(c))
	if c != nil {
		log.Printf("[server] hosted probe policy: web_search=%t timeout=%ds effort=%q early_stop=%t",
			c.HostedProbe.WebSearchEnabled, c.HostedProbe.TimeoutSeconds, c.HostedProbe.Effort, c.HostedProbe.EarlyStop)
	}
}
