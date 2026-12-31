package proxypool

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type exitTransport func(*http.Request) *http.Response

func (f exitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req), nil
}

func exitResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

// 通过节点自己的 transport 模拟健康检查成功、ip-api 超时和两个 HTTPS 回显源。
func TestExitProbeFallbackAndRetry(t *testing.T) {
	m := testManager(t, "")
	id := addProxy(t, m, "http://proxy.invalid:8080")
	if err := m.Bind("account", Binding{Mode: "fixed", ProxyID: id}); err != nil {
		t.Fatal(err)
	}
	m.SetExitLookup(true)
	tr, err := m.transportLocked(m.data.Nodes[0], "")
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	tr.RegisterProtocol("http", exitTransport(func(r *http.Request) *http.Response {
		if r.URL.Host == "health.invalid" {
			return exitResponse(200, "")
		}
		lookups++
		return exitResponse(504, "")
	}))
	aws := "192.0.2.2"
	tr.RegisterProtocol("https", exitTransport(func(r *http.Request) *http.Response {
		switch r.URL.Host {
		case "checkip.amazonaws.com":
			return exitResponse(200, aws+"\n")
		case "api.ipify.org":
			return exitResponse(200, "192.0.2.1")
		default:
			t.Errorf("unexpected host %s", r.URL.Host)
			return exitResponse(500, "")
		}
	}))
	probe(t, m, id)
	if p := m.Snapshot().Proxies[0]; p.Status != "healthy" || p.Exit.IP != "" {
		t.Fatalf("conflicting exits: %+v", p)
	}
	if records, err := m.RecentExits("account"); err != nil || len(records) != 0 {
		t.Fatalf("saved ambiguous IP: %+v, %v", records, err)
	}
	probe(t, m, id)
	if lookups != 1 {
		t.Fatal("failed lookup was not rate limited")
	}
	m.exit[id] = ExitInfo{At: time.Now().Add(-time.Minute)}
	aws = "::ffff:192.0.2.1"
	probe(t, m, id)
	if got := m.Snapshot().Proxies[0]; got.Exit.IP != "192.0.2.1" || got.RegionKey != "" {
		t.Fatalf("automatic retry: %+v", got)
	}
	if records, err := m.RecentExits("account"); err != nil || len(records) != 1 || records[0].IP != "192.0.2.1" {
		t.Fatalf("history: %+v, %v", records, err)
	}
	preview, err := m.Balance([]BalanceAccount{{UID: "account"}}, BalanceOptions{Strategy: BalanceReuseIP, DryRun: true})
	if err != nil || preview.ReusedIP != 1 || preview.UnknownIPProxies != 0 || preview.Changed != 0 {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	probe(t, m, id)
	if lookups != 2 {
		t.Fatal("successful fallback missed cache")
	}
	for _, target := range []string{id, ""} {
		if err := m.RequestCheck(target); err != nil {
			t.Fatal(err)
		}
		probe(t, m, id)
	}
	if lookups != 4 {
		t.Fatal("manual checks did not refresh cached IP")
	}
	m.SetExitLookup(false)
	if err := m.RequestCheck(id); err != nil {
		t.Fatal(err)
	}
	probe(t, m, id)
	if lookups != 4 {
		t.Fatal("manual check ignored disabled lookup")
	}
}

func TestExitProbeCancelledStartup(t *testing.T) {
	m := testManager(t, "")
	id := addProxy(t, m, "http://proxy.invalid:8080")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr, err := m.transportLocked(m.data.Nodes[0], "")
	if err != nil {
		t.Fatal(err)
	}
	tr.RegisterProtocol("http", exitTransport(func(*http.Request) *http.Response {
		cancel()
		return exitResponse(200, "")
	}))
	m.CheckAll(ctx)
	if ctx.Err() == nil || !m.health[id].attemptedAt.IsZero() || m.checking[id] {
		t.Fatal("cancelled startup check postponed periodic probe")
	}
}

func TestExitProbeRejectsInvalidAddresses(t *testing.T) {
	for _, ip := range []string{"<html>", "192.0.2.1,192.0.2.2", "127.0.0.1", "::", "::ffff:10.0.0.1", "100.64.0.1", "fe80::1%eth0", "fc00::1"} {
		if publicExitIP(ip) != "" {
			t.Errorf("accepted %q", ip)
		}
	}
}

func TestExitProbeReportsProxyAuthFailure(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	m := testManager(t, "")
	m.SetExitLookup(true)
	id := addProxy(t, m, proxy.URL)
	for _, scheme := range []string{"http", "https"} {
		m.data.Settings.URL = scheme + "://health.invalid/"
		probe(t, m, id)
		p := m.Snapshot().Proxies[0]
		if p.LastError != "proxy authentication failed (HTTP 407)" || !p.Exit.At.IsZero() {
			t.Fatalf("%s: expected proxy authentication failure before exit lookup, got %+v", scheme, p)
		}
	}
}
