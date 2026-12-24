package panel

import (
	"net/http"

	"github.com/misakano7545/workbuddy2api-panel/internal/proxypool"
)

// proxyBatchDelete 批量/一键删除代理（可选自动解绑账号与分区默认出口），
// 挂载在 fork_ext.go 的独立路由，避免侵入上游 proxies.go。
func (p *Panel) proxyBatchDelete(w http.ResponseWriter, r *http.Request) {
	if !p.proxyReady(w) {
		return
	}
	var body proxypool.BatchDeleteOptions
	if !proxyBody(w, r, &body) {
		return
	}
	p.proxyAccountMu.Lock()
	defer p.proxyAccountMu.Unlock()
	result, err := p.cfg.ProxyPool.BatchDelete(body)
	if err != nil {
		proxyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}
