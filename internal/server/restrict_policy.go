package server

import (
	"log"
	"sync/atomic"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
)

// RestrictionPolicy 控制 11140 域级连坐策略。零值回落 upstream 默认变量；
// 显式关闭缩放与平静期重置使用独立布尔字段，避免零值结构体改变既有调用方行为。
type RestrictionPolicy struct {
	WaveWindow       time.Duration
	WaveMin          int
	WaveDiv          int
	DisableWaveScale bool
	HoldBase         time.Duration
	HoldMax          time.Duration
	CalmReset        time.Duration
	DisableCalmReset bool
}

func (p RestrictionPolicy) normalized() RestrictionPolicy {
	if p.WaveWindow <= 0 {
		p.WaveWindow = restrictionWaveWindow
	}
	if p.WaveMin <= 0 {
		p.WaveMin = restrictionWaveMin
	}
	if p.WaveDiv <= 0 {
		p.WaveDiv = restrictionWaveDiv
	}
	if p.HoldBase <= 0 {
		p.HoldBase = restrictionHoldBase
	}
	if p.HoldMax <= 0 {
		p.HoldMax = restrictionHoldMax
	}
	if p.HoldMax < p.HoldBase {
		p.HoldMax = p.HoldBase
	}
	if p.CalmReset <= 0 {
		p.CalmReset = restrictionCalmReset
	}
	return p
}

func (p RestrictionPolicy) threshold(healthy int) int {
	if p.DisableWaveScale || p.WaveDiv <= 0 {
		return p.WaveMin
	}
	if scaled := healthy / p.WaveDiv; scaled > p.WaveMin {
		return scaled
	}
	return p.WaveMin
}

type restrictionSettings struct {
	hold   time.Duration
	policy RestrictionPolicy
}

type restrictionSettingsStore struct {
	value atomic.Pointer[restrictionSettings]
}

func (s *restrictionSettingsStore) set(hold time.Duration, policy RestrictionPolicy) {
	s.value.Store(&restrictionSettings{hold: hold, policy: policy})
}

func (s *restrictionSettingsStore) load() restrictionSettings {
	if settings := s.value.Load(); settings != nil {
		return *settings
	}
	return restrictionSettings{}
}

// RestrictionRealmStatus 是面板展示用的域级连坐状态。
type RestrictionRealmStatus struct {
	Paused           bool      `json:"paused"`
	RemainingSeconds int64     `json:"remaining_seconds"`
	Until            time.Time `json:"until,omitempty"`
	Hits             int       `json:"hits"`
	Threshold        int       `json:"threshold"`
	Healthy          int       `json:"healthy"`
	Streak           int       `json:"streak"`
	LastRestrictedAt time.Time `json:"last_restricted_at,omitempty"`
}

// RestrictionStatus 是当前生效的 11140 连坐配置与各域状态。
type RestrictionStatus struct {
	HoldSeconds          int64                             `json:"hold_seconds"`
	WaveWindowSeconds    int64                             `json:"wave_window_seconds"`
	WaveMin              int                               `json:"wave_min"`
	WaveDiv              int                               `json:"wave_div"`
	HoldBaseSeconds      int64                             `json:"hold_base_seconds"`
	HoldMaxSeconds       int64                             `json:"hold_max_seconds"`
	CalmResetSeconds     int64                             `json:"calm_reset_seconds"`
	WaveScaleDisabled    bool                              `json:"wave_scale_disabled"`
	CalmResetDisabled    bool                              `json:"calm_reset_disabled"`
	Realms               map[string]RestrictionRealmStatus `json:"realms"`
	ActivePauseUnchanged bool                              `json:"active_pause_unchanged"`
}

func (g *restrictionGate) noteWithPolicy(realm, uid string, hold time.Duration, healthy int, policy RestrictionPolicy) bool {
	if hold <= 0 {
		return false
	}
	p := policy.normalized()
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[string]*restrictionState{}
	}
	st := g.m[realm]
	if st == nil {
		st = &restrictionState{hits: map[string]time.Time{}}
		g.m[realm] = st
	}
	if !p.DisableCalmReset && !st.last.IsZero() && now.Sub(st.last) > p.CalmReset {
		st.streak = 0
	}
	st.last = now
	if st.until.After(now) {
		return false
	}

	for u, t := range st.hits {
		if now.Sub(t) > p.WaveWindow {
			delete(st.hits, u)
		}
	}
	st.hits[uid] = now
	need := p.threshold(healthy)
	if len(st.hits) < need {
		return false
	}
	st.streak++
	pause := p.HoldBase
	for idx := 1; idx < st.streak && pause < p.HoldMax; idx++ {
		if pause > p.HoldMax/2 {
			pause = p.HoldMax
			break
		}
		pause *= 2
	}
	if pause > p.HoldMax {
		pause = p.HoldMax
	}
	if pause > hold {
		pause = hold
	}
	st.until = now.Add(pause)
	st.hits = map[string]time.Time{}
	log.Printf("WARN: [server] upstream restriction wave realm=%q: %d accounts restricted within %s (threshold %d, %d healthy), dispatch paused %s (until %s, streak=%d)",
		realm, need, p.WaveWindow, need, healthy, pause, st.until.Format(time.RFC3339), st.streak)
	return true
}

func (g *restrictionGate) status(realm string, healthy int, policy RestrictionPolicy) RestrictionRealmStatus {
	p := policy.normalized()
	now := time.Now()
	out := RestrictionRealmStatus{Threshold: p.threshold(healthy), Healthy: healthy}
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.m[realm]
	if st == nil {
		return out
	}
	for _, t := range st.hits {
		if now.Sub(t) <= p.WaveWindow {
			out.Hits++
		}
	}
	out.Streak = st.streak
	out.LastRestrictedAt = st.last
	if remain := st.until.Sub(now); remain > 0 {
		out.Paused = true
		out.RemainingSeconds = int64((remain + time.Second - 1) / time.Second)
		out.Until = st.until
	}
	return out
}

func (h *Handler) noteRestrictionWithPolicy(acct *auth.Auth) {
	settings := h.restrictionSettings.load()
	h.restrict.noteWithPolicy(acct.Realm(), acct.UID, settings.hold, h.realmHealthy(acct.Realm()), settings.policy)
}

// SetRestrictionSettings 热替换 11140 连坐策略。已在暂停中的域保持原截止时刻，
// 新策略从下一次判定开始生效；如需立即放行仍走 ReleaseRestriction。
func (h *Handler) SetRestrictionSettings(hold time.Duration, policy RestrictionPolicy) {
	h.restrictionSettings.set(hold, policy)
}

// RestrictionStatus 返回当前生效的连坐策略和 cn/global 两域状态。
func (h *Handler) RestrictionStatus() RestrictionStatus {
	settings := h.restrictionSettings.load()
	p := settings.policy.normalized()
	disableScale := p.DisableWaveScale || p.WaveDiv <= 0
	waveDiv := p.WaveDiv
	if disableScale {
		waveDiv = 0
	}
	out := RestrictionStatus{
		HoldSeconds:          int64(settings.hold / time.Second),
		WaveWindowSeconds:    int64(p.WaveWindow / time.Second),
		WaveMin:              p.WaveMin,
		WaveDiv:              waveDiv,
		HoldBaseSeconds:      int64(p.HoldBase / time.Second),
		HoldMaxSeconds:       int64(p.HoldMax / time.Second),
		CalmResetSeconds:     int64(p.CalmReset / time.Second),
		WaveScaleDisabled:    disableScale,
		CalmResetDisabled:    p.DisableCalmReset,
		Realms:               map[string]RestrictionRealmStatus{},
		ActivePauseUnchanged: true,
	}
	if p.DisableCalmReset {
		out.CalmResetSeconds = 0
	}
	for _, realm := range []string{"cn", "global"} {
		out.Realms[realm] = h.restrict.status(realm, h.realmHealthy(realm), settings.policy)
	}
	return out
}
