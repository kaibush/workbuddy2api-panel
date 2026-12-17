package proxypool

// FixedProxyMap 返回账号 UID -> 固定绑定代理 ID 的只读快照。
// 仅包含显式 fixed 绑定；随机与直连账号不包含在内。
func (m *Manager) FixedProxyMap() map[string]string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.data.Bindings) == 0 {
		return nil
	}
	out := make(map[string]string, len(m.data.Bindings))
	for uid, binding := range m.data.Bindings {
		if binding.Mode == "fixed" && binding.ProxyID != "" {
			out[uid] = binding.ProxyID
		}
	}
	return out
}
