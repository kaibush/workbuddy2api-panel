package panel

import (
	_ "embed"
	"net/http"
	"strings"
)

//go:embed fork_ext.js
var forkExtJS []byte

func init() {
	// 静态脚本白名单与内容指纹注入集中在 fork 独立文件，减少与上游 index.go / panel.go / app.js 的耦合。
	publicPanelPaths["/panel/fork_ext.js"] = struct{}{}
	tag := `<script src="fork_ext.js?v=` + fingerprint(forkExtJS) + `"></script>`
	s := string(indexHTML)
	if idx := strings.LastIndex(s, "</body>"); idx >= 0 {
		indexHTML = []byte(s[:idx] + tag + "\n" + s[idx:])
	}
}

// registerForkRoutes 集中挂载 fork 扩展路由（静态扩展脚本、11140 熔断状态、账号详情、代理均衡与批量删除）。
func (p *Panel) registerForkRoutes() {
	p.mux.HandleFunc("GET /panel/fork_ext.js", p.forkExtScript)
	p.mux.HandleFunc("GET /panel/api/restriction", p.restrictionStatus)
	p.mux.HandleFunc("GET /panel/api/accounts/{uid}/detail", p.accountDetail)
	p.mux.HandleFunc("POST /panel/api/proxies/balance", p.proxyBalance)
	p.mux.HandleFunc("POST /panel/api/proxies/batch-delete", p.proxyBatchDelete)
}

// forkExtScript 输出 fork 前端扩展脚本（同源脚本，满足严格 CSP script-src 'self'）。
func (p *Panel) forkExtScript(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(forkExtJS)
}
