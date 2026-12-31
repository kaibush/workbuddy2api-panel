package proxypool

import "fmt"

// 换池时优先保留已知出口，再从每个账号最近的 IP 往前找。只在同一 IP
// 的多个节点间比较负载，避免为了均分账号把本可复用的出口换掉。
func (m *Manager) reuseExitIPs(targets []balanceTarget, proxies []*balanceProxy, byID map[string]*balanceProxy, assign map[string]string, result *BalanceResult) ([]balanceTarget, error) {
	byIP := make(map[string][]*balanceProxy)
	for _, p := range proxies {
		p.cap = len(targets)
		ip := exitIP(m.exit[p.id].IP)
		if ip == "" {
			result.UnknownIPProxies++
			continue
		}
		byIP[ip] = append(byIP[ip], p)
	}

	if err := m.openExitHistoryLocked(false); err != nil {
		return nil, fmt.Errorf("读取出口历史失败: %w", err)
	}
	available := func(ip string) bool { return len(byIP[ip]) > 0 }

	// 先把仍在用的固定节点计入负载，再给需要换节点的账号挑同 IP 代理。
	for _, target := range targets {
		if p := byID[target.current]; p != nil && exitIP(m.exit[p.id].IP) != "" {
			p.assign(target, assign)
			result.ReusedIP++
		}
	}
	var pending []balanceTarget
	for _, target := range targets {
		if assign[target.UID] != "" {
			continue
		}
		// 查不到当前节点 IP 且没有可复用的历史出口时，仍保留健康绑定。
		p := byID[target.current]
		if len(byIP) > 0 {
			ip, older, err := m.history.match(target.UID, available)
			if err != nil {
				return nil, fmt.Errorf("读取出口历史失败: %w", err)
			}
			if ip != "" {
				p = chooseBalanceProxy(byIP[ip], realmKeyOrUnknown(target.Realm))
				result.ReusedIP++
				if older {
					result.OlderIP++
				}
			}
		}
		if p == nil {
			pending = append(pending, target)
			continue
		}
		p.assign(target, assign)
	}
	return pending, nil
}
