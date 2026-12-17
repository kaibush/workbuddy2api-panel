package server

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// 11140 风控连坐保护（吸收 workbuddy2api-hub 的 restriction hold）。
//
// 上游把「账号存在异常行为，已被限制使用」（403 / code 11140，判据见 upstream/restrict.go）
// 判在设备与出口上，不是判在单个账号上。原来的处置是「禁用这个号、立刻换下一个号继续同一
// 请求」，于是一个客户端请求能顺着轮转把池子挨个撞一遍（hub #422 实测：一次任务 7 个号全封）。
//
// 两道闸：
//  1. 命中即停手：禁用该号，本请求不再换号（chatCompletions 的 HTTP 错误与首帧否决两条路径）；
//  2. 同一域、同一窗口内达到策略阈值的不同账号被限制 → 判为连坐扫荡，该域按策略退避暂停；
//     暂停期间该域的 chat 请求快速失败（503 + Retry-After）。
//
// 为什么按域（cn / global）而不是全池：两个域是两套独立的上游服务（不同域名、不同账号体系、
// 各自的风控），CN 的扫荡说明不了 global 的出口有没有被盯上；全池暂停会把一个域的风控事件
// 放大成整个网关停摆。更细的按出口（代理路由）分组需要 Handler 知道每个号的路由，
// 目前拿不到，按域是能确定成立的最小范围。
//
// 作用域：只挂 chat 主链路（11140 由 chat 返回，其余端点的流量与风险都小得多）。状态在进程内、
// 重启清零——「暂停」的意思是「现在先别打」，重启后重新判定即可。

// 默认阈值随池子规模缩放（2026-11-13 事故）：曾经固定「2 个号被封 → 全站停派 30 分钟」，
// 在 340 个号的池子上等于 0.6% 的账号出事就让 100% 的请求失败；当天封号潮持续，于是
// 11:11→14:44、21:41→23:41 连续停派，4,036 条请求以 503 快速失败（客户端表现为
// 「没想完也没作答就断了」），而同期被封的账号并没有因此少掉。现在阈值取「本域可用号数的
// 1/10」（下限 2）：340 个号的池子要 15 分钟内封掉 34 个才判扫荡。
//
// 暂停时长也要退避：固定 30 分钟在持续扫荡下会变成「刚解除就再次触发」的连续黑障。
// 现在首次 30 秒，连续触发按 2 倍升到上限 10 分钟（且不超过 upstream.restriction_hold_seconds），
// 平静 30 分钟没有新限制就清零重来。上述均为兼容默认值，可用 upstream.restriction_* 调整。
//
// restrictionWaveWindow 连坐判定窗口；restrictionWaveMin 阈值下限；restrictionWaveDiv 池子
// 每多少个可用号把阈值抬 1（0/负 = 不缩放，退回固定阈值）。单号反复 11140 归账号自己的禁用，
// 不触发暂停。var 只为测试能调短。
var (
	restrictionWaveWindow = 15 * time.Minute
	restrictionWaveMin    = 2
	restrictionWaveDiv    = 10
	// restrictionHoldBase 首次暂停时长；restrictionHoldMax 退避上限（与配置取小）。
	restrictionHoldBase = 30 * time.Second
	restrictionHoldMax  = 10 * time.Minute
	// restrictionCalmReset 这么久没有新的限制就把连续计数清零（扫荡过去后重新从 30 秒起）。
	restrictionCalmReset = 30 * time.Minute
)

// RestrictionPolicy 11140 域级连坐策略。零值回落旧默认值；显式关闭缩放与
// 平静期重置使用独立布尔字段，避免零值 Config 无意改变既有调用方的行为。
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

// restrictionThreshold 本域可用号数 → 触发扫荡所需的不同账号数。
// healthy<=0（拿不到池子规模）时退回固定下限：宁可早停，也不要在未知规模的池子上放行。
func restrictionThreshold(healthy int) int {
	return (RestrictionPolicy{}).normalized().threshold(healthy)
}

func (p RestrictionPolicy) threshold(healthy int) int {
	if p.DisableWaveScale || p.WaveDiv <= 0 {
		return p.WaveMin
	}
	if n := healthy / p.WaveDiv; n > p.WaveMin {
		return n
	}
	return p.WaveMin
}

type restrictionState struct {
	hits   map[string]time.Time // uid → 最近一次被限制的时刻（窗内，惰性剪枝）
	until  time.Time            // 该域暂停截止；零值 = 未暂停
	streak int                  // 连续触发次数（决定本次暂停时长）
	last   time.Time            // 最近一次限制时刻（判平静清零）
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

// restrictionGate 按域的连坐状态机。零值可用。
type restrictionGate struct {
	mu sync.Mutex
	m  map[string]*restrictionState
}

// note 记一次 uid 在 realm 上的账号风控限制，返回本次是否触发该域暂停。hold <= 0 表示配置
// 关掉了暂停（只保留「命中即停手」）。healthy 是本域当前可用号数，用于缩放阈值。
//
// 同一 uid 重复命中只更新时间、不增计数（口径是「不同账号数」），一个号被反复重试不会把
// 暂停骗出来；判定成立后清空窗口，暂停解除后要全新的一轮才再触发。
func (g *restrictionGate) note(realm, uid string, hold time.Duration, healthy int) bool {
	return g.noteWithPolicy(realm, uid, hold, healthy, RestrictionPolicy{})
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
	// 熔断前已发出的请求可能在暂停期间才返回 11140。保留原暂停，
	// 不把这批在途失败计入下一轮，也不重新计算（或缩短）暂停。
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
	// 连续触发按 2 倍退避，上限 min(总上限, 策略上限)。先判上限再乘，避免溢出。
	st.streak++
	pause := p.HoldBase
	for i := 1; i < st.streak && pause < p.HoldMax; i++ {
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
	if d := st.until.Sub(now); d > 0 {
		out.Paused = true
		out.RemainingSeconds = int64((d + time.Second - 1) / time.Second)
		out.Until = st.until
	}
	return out
}

// remaining realm 的暂停剩余时长（0 = 未暂停，可正常派发）。
func (g *restrictionGate) remaining(realm string) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	if st := g.m[realm]; st != nil {
		if d := time.Until(st.until); d > 0 {
			return d
		}
	}
	return 0
}

// release 立即解除所有域的暂停（面板「一键解除」）：清掉截止时刻，连坐计数与
// 连续触发 streak 一并归零——人工判断「这一波过去了」就从策略的首次暂停时长重来。
// 返回被解除的域与原本剩余时长，供面板回显（没有暂停时为空 map）。
func (g *restrictionGate) release() map[string]string {
	now := time.Now()
	g.mu.Lock()
	out := map[string]string{}
	for realm, st := range g.m {
		if st == nil {
			continue
		}
		if d := st.until.Sub(now); d > 0 {
			out[realm] = d.Round(time.Second).String()
		}
		st.until = time.Time{}
		st.hits = map[string]time.Time{}
		st.streak = 0
		st.last = time.Time{}
	}
	g.mu.Unlock()
	if len(out) > 0 {
		log.Printf("WARN: [server] restriction hold released manually: %v", out)
	}
	return out
}

// noteRestriction 账号处置之后调用：本次失败若是 11140 账号限制（任一形态），计入所属域的
// 连坐判定并返回 true，调用方据此停止换号——换下一个号等于把它也送进风控。
func (h *Handler) noteRestriction(acct *auth.Auth, kind upstream.ErrKind, body string) bool {
	if kind != upstream.ErrAccountFault || !upstream.IsAccountRestriction(body) {
		return false
	}
	settings := h.restrictionSettings.load()
	h.restrict.noteWithPolicy(acct.Realm(), acct.UID, settings.hold, h.realmHealthy(acct.Realm()), settings.policy)
	return true
}

// realmHealthy 本域可用号数，供连坐阈值缩放；拿不到（未配池子）返回 0 = 用固定下限。
func (h *Handler) realmHealthy(realm string) int {
	if h.cfg.Pool == nil {
		return 0
	}
	_, healthy, _, _, _ := h.cfg.Pool.CountsDetailedForRealm(realm)
	return healthy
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

// ReleaseRestriction 立即解除所有域的 11140 连坐暂停（面板按钮的唯一入口）。
// 返回被解除的域与原本剩余时长；没有暂停时为空 map。网关自身没有任何自动解除
// 之外的路径——这是给操作者「我看过了，这一波过去了」的手动出口。
func (h *Handler) ReleaseRestriction() map[string]string {
	return h.restrict.release()
}
