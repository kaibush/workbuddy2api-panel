package session

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"strings"
	"time"
)

const (
	AssignHash           = "hash"
	AssignLeastLoaded    = "least_loaded"
	DefaultActiveWindow  = 5 * time.Minute
	softCapMinMeanTokens = 500_000.0
)

// AccountLoad 单个可用账号在指定模型上的实时负载快照。
type AccountLoad struct {
	UID           string
	InFlight      int64
	InFlightLimit int
	WindowTokens  int64
	UsedSeq       uint64
	ProxyID       string
	Expiring      bool
}

// Policy 会话粘性可热更新策略。
type Policy struct {
	TTL            time.Duration
	AssignStrategy string
	ActiveWindow   time.Duration
	SoftCapRatio   float64
}

// NormalizeAssignStrategy 归一化新会话分配策略名（空或未知值回落 hash）。
func NormalizeAssignStrategy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AssignLeastLoaded, "least-loaded", "leastloaded", "ll":
		return AssignLeastLoaded
	default:
		return AssignHash
	}
}

func normalizePolicy(policy Policy) Policy {
	if policy.TTL <= 0 {
		policy.TTL = 30 * time.Minute
	}
	policy.AssignStrategy = NormalizeAssignStrategy(policy.AssignStrategy)
	if policy.ActiveWindow <= 0 {
		policy.ActiveWindow = DefaultActiveWindow
	}
	if policy.ActiveWindow > policy.TTL {
		policy.ActiveWindow = policy.TTL
	}
	if policy.SoftCapRatio < 0 || math.IsNaN(policy.SoftCapRatio) || math.IsInf(policy.SoftCapRatio, 0) {
		policy.SoftCapRatio = 0
	}
	return policy
}

// SetPolicy 热更新会话粘性策略（TTL / 分配算法 / 热缓存窗口 / 软水位倍率）。
func (r *Router) SetPolicy(policy Policy) {
	normalized := normalizePolicy(policy)
	r.mu.Lock()
	r.cfg.TTL = normalized.TTL
	r.cfg.AssignStrategy = normalized.AssignStrategy
	r.cfg.ActiveWindow = normalized.ActiveWindow
	r.cfg.SoftCapRatio = normalized.SoftCapRatio
	r.mu.Unlock()
}

// SetLoadForModel 注入模型维度的账号负载快照提供器（可在依赖装配完成后注入）。
func (r *Router) SetLoadForModel(fn func(model string) []AccountLoad) {
	r.mu.Lock()
	r.cfg.LoadForModel = fn
	r.mu.Unlock()
}

func (r *Router) policyAndLoader() (Policy, func(model string) []AccountLoad) {
	r.mu.RLock()
	policy := Policy{
		TTL:            r.cfg.TTL,
		AssignStrategy: r.cfg.AssignStrategy,
		ActiveWindow:   r.cfg.ActiveWindow,
		SoftCapRatio:   r.cfg.SoftCapRatio,
	}
	loader := r.cfg.LoadForModel
	r.mu.RUnlock()
	return normalizePolicy(policy), loader
}

func (r *Router) currentTTL() time.Duration {
	r.mu.RLock()
	ttl := r.cfg.TTL
	r.mu.RUnlock()
	if ttl <= 0 {
		return 30 * time.Minute
	}
	return ttl
}

// ActiveSessionCounts 返回当前各账号在热缓存窗口内的活跃 lead 会话数。
func (r *Router) ActiveSessionCounts() map[string]int {
	now := time.Now()
	r.mu.RLock()
	defer r.mu.RUnlock()
	window := r.cfg.ActiveWindow
	if window <= 0 {
		window = DefaultActiveWindow
	}
	counts := make(map[string]int)
	for _, item := range r.entries {
		if now.Sub(item.lastActive) > window {
			continue
		}
		if lead := item.lead(); lead != "" {
			counts[lead]++
		}
	}
	return counts
}

func meanWindowTokens(loads []AccountLoad) float64 {
	if len(loads) == 0 {
		return 0
	}
	var sum int64
	for _, item := range loads {
		if item.WindowTokens > 0 {
			sum += item.WindowTokens
		}
	}
	return float64(sum) / float64(len(loads))
}

func isSoftOverloaded(uid string, loads []AccountLoad, softCapRatio float64) bool {
	if softCapRatio <= 0 || len(loads) < 2 {
		return false
	}
	meanTokens := meanWindowTokens(loads)
	if meanTokens < softCapMinMeanTokens {
		return false
	}
	threshold := meanTokens * softCapRatio
	leadOver := false
	hasLighter := false
	for _, item := range loads {
		if item.UID == uid && float64(item.WindowTokens) > threshold {
			leadOver = true
		}
		if item.UID != uid && float64(item.WindowTokens) < meanTokens {
			hasLighter = true
		}
	}
	return leadOver && hasLighter
}

func tieBreakHash(key, uid string) uint64 {
	sum := sha256.Sum256([]byte(key + "\x00" + uid))
	return binary.BigEndian.Uint64(sum[:8])
}

func (r *Router) pickLeastLoadedLocked(key string, loads []AccountLoad, now time.Time, activeWindow time.Duration, softCapRatio float64) string {
	if len(loads) == 0 {
		return ""
	}
	activeBind := make(map[string]int, len(loads))
	for _, item := range r.entries {
		if now.Sub(item.lastActive) > activeWindow {
			continue
		}
		if lead := item.lead(); lead != "" {
			activeBind[lead]++
		}
	}

	meanTokens := meanWindowTokens(loads)
	softActive := softCapRatio > 0 && meanTokens >= softCapMinMeanTokens
	softThreshold := meanTokens * softCapRatio

	proxyPressure := make(map[string]float64)
	for _, item := range loads {
		if item.ProxyID == "" {
			continue
		}
		proxyPressure[item.ProxyID] += float64(item.InFlight) + float64(activeBind[item.UID])
	}

	bestUID := ""
	bestScore := math.Inf(1)
	var bestUsedSeq uint64
	var bestHash uint64

	for _, item := range loads {
		inFlightRatio := float64(item.InFlight)
		if item.InFlightLimit > 0 {
			inFlightRatio = float64(item.InFlight) / float64(item.InFlightLimit)
		}
		tokenNorm := 0.0
		if meanTokens > 0 && item.WindowTokens > 0 {
			tokenNorm = float64(item.WindowTokens) / meanTokens
		}
		score := 3.0*inFlightRatio + 2.0*float64(activeBind[item.UID]) + 1.5*tokenNorm
		if item.ProxyID != "" {
			score += 0.3 * proxyPressure[item.ProxyID]
		}
		if softActive && float64(item.WindowTokens) > softThreshold {
			score += 10.0
		}
		if item.Expiring {
			score -= 0.5
		}

		candidateHash := tieBreakHash(key, item.UID)
		better := false
		if bestUID == "" {
			better = true
		} else if math.Abs(score-bestScore) > 1e-6 {
			better = score < bestScore
		} else if item.UsedSeq != bestUsedSeq {
			better = item.UsedSeq < bestUsedSeq
		} else {
			better = candidateHash < bestHash
		}
		if better {
			bestUID = item.UID
			bestScore = score
			bestUsedSeq = item.UsedSeq
			bestHash = candidateHash
		}
	}
	return bestUID
}
