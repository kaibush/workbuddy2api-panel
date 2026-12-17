package pool

import (
	"math"
	"sort"
	"time"
)

// AccountLoadSnapshot 单个合格账号在指定模型上的实时负载快照，供会话粘性均衡分配使用。
type AccountLoadSnapshot struct {
	UID           string
	InFlight      int64
	InFlightLimit int
	WindowTokens  int64
	UsedSeq       uint64
	Expiring      bool
}

// AccountLoadsForModelRealm 返回 (realm, model) 上通过全部可用性、保底与成本层过滤的
// 账号实时负载快照。只读持 RLock，不修改池状态。
func (p *Pool) AccountLoadsForModelRealm(model, realm string) []AccountLoadSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now()
	realmOK := func(e *entry) bool { return realm == "" || e.a.Realm() == realm }

	var cands []*entry
	var exclusiveHeld []*entry
	for _, e := range p.byUID {
		if !realmOK(e) || !p.selectable(e, now, model, false) {
			continue
		}
		if p.floorBlockedForRealmModel(e, model, realm, now) {
			continue
		}
		if p.exclusiveBlockedForRealmModel(e, model, realm) {
			exclusiveHeld = append(exclusiveHeld, e)
			continue
		}
		cands = append(cands, e)
	}
	if len(cands) == 0 && len(exclusiveHeld) > 0 {
		cands = exclusiveHeld
	}
	if len(cands) == 0 {
		return nil
	}
	cands = p.prioritizeLocked(cands)

	costTier := func(e *entry) int {
		if model == "" {
			return 1
		}
		mc, ok := e.modelCostOf(model, now)
		if !ok {
			return 1
		}
		if mc.CostPer1k <= 0 {
			return 0
		}
		return 2
	}
	bestTier := 2
	for _, e := range cands {
		if tier := costTier(e); tier < bestTier {
			bestTier = tier
		}
	}

	out := make([]AccountLoadSnapshot, 0, len(cands))
	for _, e := range cands {
		if costTier(e) != bestTier {
			continue
		}
		expiring := false
		if p.preferExpiring && p.expiringUrgency(e, now) > 1 {
			expiring = true
		}
		out = append(out, AccountLoadSnapshot{
			UID:           e.a.UID,
			InFlight:      e.inFlight.Load(),
			InFlightLimit: p.inFlightLimit(e),
			WindowTokens:  e.windowTokens(model, p.balanceWindow, now),
			UsedSeq:       e.usedSeq,
			Expiring:      expiring,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

func (p *Pool) entryInFlightRatio(e *entry) float64 {
	inFlight := float64(e.inFlight.Load())
	if limit := p.inFlightLimit(e); limit > 0 {
		return inFlight / float64(limit)
	}
	return inFlight
}

// pickLeastLoadedLocked 在全候选集（无 Top 5 截断）中按实时负载从低到高选择账号：
// 在途占比 -> 窗口消耗 token -> 最久未用序号 -> UID 升序，并保留 minPickGap 防撞号。
func (p *Pool) pickLeastLoadedLocked(order []*entry, reqModel string, now time.Time) *entry {
	if len(order) == 0 {
		return nil
	}
	type candidate struct {
		entry  *entry
		ratio  float64
		tokens int64
	}
	ranked := make([]candidate, len(order))
	for idx, item := range order {
		ranked[idx] = candidate{
			entry:  item,
			ratio:  p.entryInFlightRatio(item),
			tokens: item.windowTokens(reqModel, p.balanceWindow, now),
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if math.Abs(ranked[i].ratio-ranked[j].ratio) > 1e-9 {
			return ranked[i].ratio < ranked[j].ratio
		}
		if ranked[i].tokens != ranked[j].tokens {
			return ranked[i].tokens < ranked[j].tokens
		}
		if ranked[i].entry.usedSeq != ranked[j].entry.usedSeq {
			return ranked[i].entry.usedSeq < ranked[j].entry.usedSeq
		}
		return ranked[i].entry.a.UID < ranked[j].entry.a.UID
	})
	for _, item := range ranked {
		if item.entry.lastUsed.IsZero() || now.Sub(item.entry.lastUsed) >= minPickGap {
			return item.entry
		}
	}
	return ranked[0].entry
}
