package proxypool

import (
	"errors"
	"sort"
	"strings"
)

// BatchDeleteOptions 控制代理池批量/强制删除行为（fork 低耦合扩展，不改动上游 pool.go）。
type BatchDeleteOptions struct {
	IDs    []string `json:"ids"`
	Scope  string   `json:"scope"`  // "", "ids", "all", "unhealthy", "disabled", "region"
	Region string   `json:"region"` // Scope == "region" 时的地区键（"__unknown__" 表示未知地区）
	Unbind bool     `json:"unbind"` // true 时自动解除关联的账号绑定与分区默认出口
	DryRun bool     `json:"dry_run"`
}

// BatchDeleteResult 返回批量删除（或预览）的统计结果。
type BatchDeleteResult struct {
	Matched         int      `json:"matched"`
	Deleted         int      `json:"deleted"`
	DeletedIDs      []string `json:"deleted_ids"`
	UnboundAccounts int      `json:"unbound_accounts"`
	UnboundRealms   []string `json:"unbound_realms,omitempty"`
	SkippedBound    int      `json:"skipped_bound"`
	NotFound        int      `json:"not_found"`
	Remaining       int      `json:"remaining"`
	DryRun          bool     `json:"dry_run"`
}

// BatchDelete 原子批量删除代理；当 Unbind 为 true 时同步解除所有引用目标代理的
// 账号绑定（fixed / region）与分区默认出口（cn / global），一次落盘完成。
func (m *Manager) BatchDelete(opts BatchDeleteOptions) (BatchDeleteResult, error) {
	scope := strings.ToLower(strings.TrimSpace(opts.Scope))
	if scope == "" {
		if len(opts.IDs) > 0 {
			scope = "ids"
		} else {
			return BatchDeleteResult{}, errors.New("ids or scope is required")
		}
	}
	if scope != "ids" && len(opts.IDs) > 0 {
		return BatchDeleteResult{}, errors.New("ids cannot be combined with scope " + scope)
	}
	regionFilter := strings.TrimSpace(opts.Region)
	if scope == "region" && regionFilter == "" {
		return BatchDeleteResult{}, errors.New("region is required when scope is region")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return BatchDeleteResult{}, errors.New("proxy pool is closed")
	}

	d := m.copyLocked()
	// copyLocked 未深拷贝 Realms，写前必须独立拷贝以保证落盘失败不污染内存状态。
	realmsCopy := make(map[string]Binding, len(m.data.Realms))
	for k, v := range m.data.Realms {
		realmsCopy[k] = v
	}
	d.Realms = realmsCopy

	existing := make(map[string]node, len(d.Nodes))
	for _, n := range d.Nodes {
		existing[n.ID] = n
	}

	targetOrder := make([]string, 0, len(d.Nodes))
	targetSet := make(map[string]bool)
	notFound := 0

	switch scope {
	case "ids":
		seenReq := make(map[string]bool, len(opts.IDs))
		for _, raw := range opts.IDs {
			id := strings.TrimSpace(raw)
			if id == "" || seenReq[id] {
				continue
			}
			seenReq[id] = true
			if _, ok := existing[id]; !ok {
				notFound++
				continue
			}
			targetSet[id] = true
			targetOrder = append(targetOrder, id)
		}
		if len(seenReq) == 0 {
			return BatchDeleteResult{}, errors.New("ids must contain at least one proxy id")
		}
	case "all":
		for _, n := range d.Nodes {
			targetSet[n.ID] = true
			targetOrder = append(targetOrder, n.ID)
		}
	case "unhealthy":
		for _, n := range d.Nodes {
			if n.Enabled && m.health[n.ID].status == "unhealthy" {
				targetSet[n.ID] = true
				targetOrder = append(targetOrder, n.ID)
			}
		}
	case "disabled":
		for _, n := range d.Nodes {
			if !n.Enabled {
				targetSet[n.ID] = true
				targetOrder = append(targetOrder, n.ID)
			}
		}
	case "region":
		for _, n := range d.Nodes {
			key := m.exit[n.ID].RegionKey()
			matched := (regionFilter == "__unknown__" && key == "") || (regionFilter != "__unknown__" && key == regionFilter)
			if matched {
				targetSet[n.ID] = true
				targetOrder = append(targetOrder, n.ID)
			}
		}
	default:
		return BatchDeleteResult{}, errors.New("scope must be ids, all, unhealthy, disabled or region")
	}

	boundAccountCount := make(map[string]int)
	for _, b := range d.Bindings {
		if (b.Mode == "fixed" || b.Mode == "region") && b.ProxyID != "" {
			boundAccountCount[b.ProxyID]++
		}
	}
	boundRealmCount := make(map[string]int)
	for _, b := range d.Realms {
		if b.Mode == "fixed" && b.ProxyID != "" {
			boundRealmCount[b.ProxyID]++
		}
	}

	deleteSet := make(map[string]bool, len(targetOrder))
	deletedIDs := make([]string, 0, len(targetOrder))
	skippedBound := 0
	for _, id := range targetOrder {
		if !opts.Unbind && (boundAccountCount[id] > 0 || boundRealmCount[id] > 0) {
			skippedBound++
			continue
		}
		deleteSet[id] = true
		deletedIDs = append(deletedIDs, id)
	}

	unboundAccounts := 0
	for uid, b := range d.Bindings {
		if (b.Mode == "fixed" || b.Mode == "region") && deleteSet[b.ProxyID] {
			unboundAccounts++
			delete(d.Bindings, uid)
		}
	}
	var unboundRealms []string
	for realm, b := range d.Realms {
		if b.Mode == "fixed" && deleteSet[b.ProxyID] {
			unboundRealms = append(unboundRealms, realm)
			delete(d.Realms, realm)
		}
	}
	sort.Strings(unboundRealms)

	kept := make([]node, 0, len(d.Nodes)-len(deletedIDs))
	for _, n := range d.Nodes {
		if !deleteSet[n.ID] {
			kept = append(kept, n)
		}
	}
	d.Nodes = kept

	result := BatchDeleteResult{
		Matched:         len(targetOrder),
		Deleted:         len(deletedIDs),
		DeletedIDs:      deletedIDs,
		UnboundAccounts: unboundAccounts,
		UnboundRealms:   unboundRealms,
		SkippedBound:    skippedBound,
		NotFound:        notFound,
		Remaining:       len(d.Nodes),
		DryRun:          opts.DryRun,
	}

	if opts.DryRun || len(deletedIDs) == 0 {
		return result, nil
	}
	if err := m.commitLocked(d); err != nil {
		return BatchDeleteResult{}, err
	}
	for _, id := range deletedIDs {
		m.resetLocked(id)
		delete(m.requested, id)
	}
	return result, nil
}
