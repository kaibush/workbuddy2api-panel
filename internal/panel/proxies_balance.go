package panel

import (
	"net/http"

	"github.com/misakano7545/workbuddy2api-panel/internal/proxypool"
)

func (p *Panel) proxyBalance(w http.ResponseWriter, r *http.Request) {
	if !p.proxyReady(w) {
		return
	}
	if p.cfg.Pool == nil {
		writeErr(w, http.StatusNotImplemented, "account pool not available")
		return
	}
	var body struct {
		Scope    string `json:"scope"`
		Strategy string `json:"strategy"`
		DryRun   bool   `json:"dry_run"`
	}
	if !proxyBody(w, r, &body) {
		return
	}
	if body.Scope == "" {
		body.Scope = "active"
	}
	if body.Scope != "active" && body.Scope != "all" {
		writeErr(w, http.StatusBadRequest, "balance scope must be active or all")
		return
	}
	p.proxyAccountMu.Lock()
	defer p.proxyAccountMu.Unlock()
	accounts := []proxypool.BalanceAccount{}
	excluded := 0
	for _, st := range p.cfg.Pool.List() {
		if body.Scope == "active" && st.Disabled {
			excluded++
			continue
		}
		accounts = append(accounts, proxypool.BalanceAccount{UID: st.UID, Realm: st.Realm})
	}
	result, err := p.cfg.ProxyPool.Balance(accounts, proxypool.BalanceOptions{Strategy: body.Strategy, DryRun: body.DryRun})
	if err != nil {
		proxyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "scope": body.Scope, "excluded": excluded, "result": result})
}
