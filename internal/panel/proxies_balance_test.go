package panel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/proxypool"
)

func TestProxyBalanceAPIUsesActiveAccountsByDefault(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer proxy.Close()
	manager, err := proxypool.New("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if err := manager.Configure(proxypool.Settings{URL: "http://health.invalid/", IntervalSeconds: 60, TimeoutSeconds: 5, FailureThreshold: 3, SuccessThreshold: 1}); err != nil {
		t.Fatal(err)
	}
	imported, err := manager.Import(proxy.URL)
	if err != nil || len(imported) != 1 {
		t.Fatalf("import=%+v err=%v", imported, err)
	}
	if err := manager.Probe(context.Background(), imported[0].ID); err != nil {
		t.Fatal(err)
	}
	accounts := pool.New("")
	accounts.Add(&auth.Auth{UID: "active", AccessToken: "token"})
	accounts.Add(&auth.Auth{UID: "disabled", AccessToken: "token"})
	accounts.Disable("disabled", "test")
	p := New(Config{Pool: accounts, ProxyPool: manager})
	call := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, httptest.NewRequest("POST", "/panel/api/proxies/balance", strings.NewReader(body)))
		return rec
	}
	if rec := call(`{"scope":"bogus"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid scope: %d %s", rec.Code, rec.Body.String())
	}
	rec := call(`{"dry_run":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"excluded":1`) || len(manager.Snapshot().Bindings) != 0 {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body.String())
	}
	rec = call(`{"scope":"active","strategy":"fill"}`)
	bindings := manager.Snapshot().Bindings
	if rec.Code != http.StatusOK || bindings["active"].ProxyID != imported[0].ID || bindings["disabled"].Mode != "" {
		t.Fatalf("apply: %d %s bindings=%+v", rec.Code, rec.Body.String(), bindings)
	}
}

func TestRestrictionStatusAPI(t *testing.T) {
	p := New(Config{RestrictionStatus: func() any { return map[string]any{"wave_min": 3} }})
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest("GET", "/panel/api/restriction", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"wave_min":3`) {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
}
