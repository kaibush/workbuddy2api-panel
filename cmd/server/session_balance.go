package main

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/proxypool"
	"github.com/misakano7545/workbuddy2api-panel/internal/server"
	"github.com/misakano7545/workbuddy2api-panel/internal/session"
)

func realmAwareLoadForModel(p *pool.Pool, pm *proxypool.Manager) func(model string) []session.AccountLoad {
	return func(model string) []session.AccountLoad {
		realm, bare := server.ResolveModel(model)
		snapshots := p.AccountLoadsForModelRealm(bare, realm)
		if len(snapshots) == 0 {
			return nil
		}
		var proxyMap map[string]string
		if pm != nil {
			proxyMap = pm.FixedProxyMap()
		}
		out := make([]session.AccountLoad, len(snapshots))
		for idx, item := range snapshots {
			proxyID := ""
			if proxyMap != nil {
				proxyID = proxyMap[item.UID]
			}
			out[idx] = session.AccountLoad{
				UID:           item.UID,
				InFlight:      item.InFlight,
				InFlightLimit: item.InFlightLimit,
				WindowTokens:  item.WindowTokens,
				UsedSeq:       item.UsedSeq,
				ProxyID:       proxyID,
				Expiring:      item.Expiring,
			}
		}
		return out
	}
}

func sessionPolicyOf(cfg *Config) session.Policy {
	if cfg == nil {
		return session.Policy{}
	}
	return session.Policy{
		TTL:            cfg.SessionTTL,
		AssignStrategy: cfg.SessionSticky.AssignStrategy,
		ActiveWindow:   cfg.SessionActiveWindow,
		SoftCapRatio:   cfg.SessionSticky.SoftCapRatio,
	}
}

func applySessionBalanceEnv(c *Config) {
	if v := os.Getenv("WB2A_SELECTION_STRATEGY"); v != "" {
		c.Pool.SelectionStrategy = v
	}
	if v := os.Getenv("WB2A_SESSION_TTL"); v != "" {
		c.SessionSticky.TTL = v
	}
	if v := os.Getenv("WB2A_SESSION_ASSIGN_STRATEGY"); v != "" {
		c.SessionSticky.AssignStrategy = v
	}
	if v := os.Getenv("WB2A_SESSION_ACTIVE_WINDOW"); v != "" {
		c.SessionSticky.ActiveWindow = v
	}
	if v := os.Getenv("WB2A_SESSION_SOFT_CAP_RATIO"); v != "" {
		if parsed, err := strconv.ParseFloat(v, 64); err == nil {
			c.SessionSticky.SoftCapRatio = parsed
		}
	}
}

func (c *Config) sessionBalanceEnvironmentManagedFields() []string {
	specs := []struct{ env, path, kind string }{
		{"WB2A_SELECTION_STRATEGY", "pool.selection_strategy", ""},
		{"WB2A_SESSION_TTL", "session_sticky.ttl", ""},
		{"WB2A_SESSION_ASSIGN_STRATEGY", "session_sticky.assign_strategy", ""},
		{"WB2A_SESSION_ACTIVE_WINDOW", "session_sticky.active_window", ""},
		{"WB2A_SESSION_SOFT_CAP_RATIO", "session_sticky.soft_cap_ratio", "float"},
	}
	var out []string
	for _, spec := range specs {
		val := os.Getenv(spec.env)
		if val == "" {
			continue
		}
		if spec.kind == "float" {
			if _, err := strconv.ParseFloat(val, 64); err != nil {
				continue
			}
		}
		out = append(out, spec.path)
	}
	return out
}

func (c *Config) validateSessionBalance() error {
	c.Pool.SelectionStrategy = pool.NormalizeStrategy(c.Pool.SelectionStrategy)
	rawStrategy := strings.ToLower(strings.TrimSpace(c.SessionSticky.AssignStrategy))
	switch rawStrategy {
	case "", session.AssignHash:
		c.SessionSticky.AssignStrategy = session.AssignHash
	case session.AssignLeastLoaded, "least-loaded", "leastloaded", "ll":
		c.SessionSticky.AssignStrategy = session.AssignLeastLoaded
	default:
		return fmt.Errorf("session_sticky.assign_strategy: 不支持的值 %q（可选 hash / least_loaded）", c.SessionSticky.AssignStrategy)
	}

	if strings.TrimSpace(c.SessionSticky.ActiveWindow) == "" {
		c.SessionSticky.ActiveWindow = "5m"
	}
	dur, err := time.ParseDuration(c.SessionSticky.ActiveWindow)
	if err != nil {
		return fmt.Errorf("session_sticky.active_window: %w", err)
	}
	if dur <= 0 {
		return fmt.Errorf("session_sticky.active_window: %q 必须大于 0", c.SessionSticky.ActiveWindow)
	}
	if c.SessionTTL > 0 && dur > c.SessionTTL {
		return fmt.Errorf("session_sticky.active_window (%s) 不能大于 session_sticky.ttl (%s)", c.SessionSticky.ActiveWindow, c.SessionSticky.TTL)
	}
	c.SessionActiveWindow = dur

	if math.IsNaN(c.SessionSticky.SoftCapRatio) || math.IsInf(c.SessionSticky.SoftCapRatio, 0) || c.SessionSticky.SoftCapRatio < 0 {
		return fmt.Errorf("session_sticky.soft_cap_ratio: 必须 >= 0")
	}
	if c.SessionSticky.SoftCapRatio > 0 && c.SessionSticky.SoftCapRatio < 1.0 {
		return fmt.Errorf("session_sticky.soft_cap_ratio: 开启时必须 >= 1.0（0 表示关闭）")
	}
	return nil
}
