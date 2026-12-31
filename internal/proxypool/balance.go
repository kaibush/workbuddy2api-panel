package proxypool

import (
	"errors"
	"math/rand/v2"
	"sort"
)

const (
	BalanceFill      = "fill"
	BalanceRebalance = "rebalance"
	BalanceReuseIP   = "reuse_ip"
)

// BalanceAccount 是参与代理均衡分配的账号。
type BalanceAccount struct {
	UID   string
	Realm string
}

// BalanceOptions 控制代理均衡分配的范围与写入方式。
type BalanceOptions struct {
	Strategy string
	DryRun   bool
}

// BalanceResult 汇总代理均衡分配结果，不包含代理地址或凭据。
type BalanceResult struct {
	Strategy      string         `json:"strategy"`
	DryRun        bool           `json:"dry_run"`
	Accounts      int            `json:"accounts"`
	Proxies       int            `json:"proxies"`
	Assigned      int            `json:"assigned"`
	Changed       int            `json:"changed"`
	Kept          int            `json:"kept"`
	SkippedDirect int            `json:"skipped_direct"`
	MinPerProxy   int            `json:"min_per_proxy"`
	MaxPerProxy   int            `json:"max_per_proxy"`
	Realms        map[string]int `json:"realms"`

	ReusedIP         int `json:"reused_ip,omitempty"`
	OlderIP          int `json:"older_ip,omitempty"`
	UnknownIPProxies int `json:"unknown_ip_proxies,omitempty"`
}

type balanceTarget struct {
	BalanceAccount
	current string
}

type balanceProxy struct {
	id    string
	order int
	load  int
	cap   int
	realm map[string]int
}

// Balance 把账号固定绑定到启用且健康的代理上。fill 保留仍可用的固定绑定，
// 只补未绑定或绑定失效的账号；rebalance 在尽量少换出口的前提下把数量差压到 1。
// reuse_ip 优先复用账号的历史出口，只均衡分配未命中的账号。所有策略跳过显式直连。
func (m *Manager) Balance(accounts []BalanceAccount, opts BalanceOptions) (BalanceResult, error) {
	if opts.Strategy == "" {
		opts.Strategy = BalanceFill
	}
	if opts.Strategy != BalanceFill && opts.Strategy != BalanceRebalance && opts.Strategy != BalanceReuseIP {
		return BalanceResult{}, errors.New("balance strategy must be fill, rebalance or reuse_ip")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return BalanceResult{}, errors.New("proxy pool is closed")
	}

	proxies := make([]*balanceProxy, 0, len(m.data.Nodes))
	byID := map[string]*balanceProxy{}
	for i, n := range m.data.Nodes {
		if !n.Enabled || m.health[n.ID].status != "healthy" {
			continue
		}
		p := &balanceProxy{id: n.ID, order: i, realm: map[string]int{}}
		proxies = append(proxies, p)
		byID[n.ID] = p
	}
	if len(proxies) == 0 {
		return BalanceResult{}, errors.New("no healthy enabled proxy available for balancing")
	}

	result := BalanceResult{Strategy: opts.Strategy, DryRun: opts.DryRun, Proxies: len(proxies), Realms: map[string]int{}}
	seen := map[string]bool{}
	targets := make([]balanceTarget, 0, len(accounts))
	for _, account := range accounts {
		if account.UID == "" || seen[account.UID] {
			continue
		}
		seen[account.UID] = true
		b := m.data.Bindings[account.UID]
		if b.Mode == "direct" {
			result.SkippedDirect++
			continue
		}
		current := ""
		if b.Mode == "fixed" {
			current = b.ProxyID
		}
		targets = append(targets, balanceTarget{BalanceAccount: account, current: current})
		result.Realms[realmKeyOrUnknown(account.Realm)]++
	}
	sort.Slice(targets, func(i, j int) bool {
		if a, b := realmKeyOrUnknown(targets[i].Realm), realmKeyOrUnknown(targets[j].Realm); a != b {
			return a < b
		}
		return targets[i].UID < targets[j].UID
	})
	result.Accounts = len(targets)

	assign := make(map[string]string, len(targets))
	var pending []balanceTarget
	switch opts.Strategy {
	case BalanceRebalance:
		pending = m.keepForRebalance(targets, proxies, byID, assign)
	case BalanceReuseIP:
		var err error
		pending, err = m.reuseExitIPs(targets, proxies, byID, assign, &result)
		if err != nil {
			return BalanceResult{}, err
		}
	case BalanceFill:
		for _, target := range targets {
			p := byID[target.current]
			if p == nil {
				pending = append(pending, target)
				continue
			}
			p.assign(target, assign)
		}
		for _, p := range proxies {
			p.cap = len(targets)
		}
	}

	for _, target := range pending {
		p := chooseBalanceProxy(proxies, realmKeyOrUnknown(target.Realm))
		p.assign(target, assign)
	}

	d := m.copyLocked()
	for _, target := range targets {
		next := assign[target.UID]
		if target.current == next {
			result.Kept++
		} else {
			result.Changed++
		}
		d.Bindings[target.UID] = Binding{Mode: "fixed", ProxyID: next}
	}
	result.Assigned = len(assign)
	result.MinPerProxy, result.MaxPerProxy = balanceRange(proxies)
	if opts.DryRun || result.Changed == 0 {
		return result, nil
	}
	if err := m.commitLocked(d); err != nil {
		return BalanceResult{}, err
	}
	return result, nil
}

func (p *balanceProxy) assign(target balanceTarget, assignments map[string]string) {
	assignments[target.UID] = p.id
	p.load++
	p.realm[realmKeyOrUnknown(target.Realm)]++
}

func (m *Manager) keepForRebalance(targets []balanceTarget, proxies []*balanceProxy, byID map[string]*balanceProxy, assign map[string]string) []balanceTarget {
	existing := map[string][]balanceTarget{}
	for _, target := range targets {
		if byID[target.current] != nil {
			existing[target.current] = append(existing[target.current], target)
		}
	}
	base, extra := len(targets)/len(proxies), len(targets)%len(proxies)
	ranked := append([]*balanceProxy{}, proxies...)
	sort.Slice(ranked, func(i, j int) bool {
		if a, b := len(existing[ranked[i].id]), len(existing[ranked[j].id]); a != b {
			return a > b
		}
		return ranked[i].order < ranked[j].order
	})
	for i, p := range ranked {
		p.cap = base
		if i < extra {
			p.cap++
		}
	}

	var pending []balanceTarget
	for _, p := range proxies {
		for i, target := range existing[p.id] {
			if i >= p.cap {
				pending = append(pending, target)
				continue
			}
			p.assign(target, assign)
		}
	}
	for _, target := range targets {
		if byID[target.current] == nil {
			pending = append(pending, target)
		}
	}
	sort.Slice(pending, func(i, j int) bool {
		if a, b := realmKeyOrUnknown(pending[i].Realm), realmKeyOrUnknown(pending[j].Realm); a != b {
			return a < b
		}
		return pending[i].UID < pending[j].UID
	})
	return pending
}

func chooseBalanceProxy(proxies []*balanceProxy, realm string) *balanceProxy {
	var best *balanceProxy
	for _, p := range proxies {
		if p.load >= p.cap {
			continue
		}
		if best == nil || p.load < best.load ||
			(p.load == best.load && p.realm[realm] < best.realm[realm]) ||
			(p.load == best.load && p.realm[realm] == best.realm[realm] && p.order < best.order) {
			best = p
		}
	}
	return best
}

func balanceRange(proxies []*balanceProxy) (int, int) {
	minLoad, maxLoad := proxies[0].load, proxies[0].load
	for _, p := range proxies[1:] {
		if p.load < minLoad {
			minLoad = p.load
		}
		if p.load > maxLoad {
			maxLoad = p.load
		}
	}
	return minLoad, maxLoad
}

func realmKeyOrUnknown(realm string) string {
	if key := realmKey(realm); key != "" {
		return key
	}
	return "unknown"
}

func leastBoundNode(ids []string, bindings map[string]Binding) string {
	if len(ids) == 0 {
		return ""
	}
	counts := map[string]int{}
	for _, b := range bindings {
		if b.Mode == "fixed" {
			counts[b.ProxyID]++
		}
	}
	minCount := counts[ids[0]]
	for _, id := range ids[1:] {
		if counts[id] < minCount {
			minCount = counts[id]
		}
	}
	candidates := make([]string, 0, len(ids))
	for _, id := range ids {
		if counts[id] == minCount {
			candidates = append(candidates, id)
		}
	}
	return candidates[rand.IntN(len(candidates))]
}
