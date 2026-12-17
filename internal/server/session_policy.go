package server

import "github.com/misakano7545/workbuddy2api-panel/internal/session"

// SetSessionPolicy 热更新会话粘性路由策略（未启用粘性时为空操作）。
func (h *Handler) SetSessionPolicy(policy session.Policy) {
	if h == nil || h.cfg.Session == nil {
		return
	}
	h.cfg.Session.SetPolicy(policy)
}
