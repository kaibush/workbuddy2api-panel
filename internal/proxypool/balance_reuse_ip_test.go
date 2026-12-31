package proxypool

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestReuseIPAcrossPoolReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy-pool.json")
	m := testManager(t, path)
	old := addProxy(t, m, "http://old.example:8080")
	for _, uid := range []string{"a", "b", "c"} {
		if err := m.Bind(uid, Binding{Mode: "fixed", ProxyID: old}); err != nil {
			t.Fatal(err)
		}
	}
	// 模拟升级时已经存在绑定，重启后才首次获取出口画像。
	m.Close()
	m = testManager(t, path)
	m.setExitLocked(old, ExitInfo{IP: "::ffff:192.0.2.1", At: time.Now()})
	m.setExitLocked(old, ExitInfo{IP: "192.0.2.2", At: time.Now()})
	m.setExitLocked(old, ExitInfo{At: time.Now()}) // 查询失败不能覆盖历史
	if _, err := m.BatchDelete(BatchDeleteOptions{Scope: "all", Unbind: true}); err != nil {
		t.Fatal(err)
	}
	m.Close()

	m = testManager(t, path)
	fresh := addProxy(t, m, "http://new.example:8000")
	match := addProxy(t, m, "http://new.example:8001")
	bad := addProxy(t, m, "http://new.example:8002")
	m.health[fresh] = health{status: "healthy"}
	m.health[match] = health{status: "healthy"}
	m.health[bad] = health{status: "unhealthy"}
	m.exit[fresh] = ExitInfo{IP: "192.0.2.3"}
	m.exit[match] = ExitInfo{IP: "192.0.2.1"}
	m.exit[bad] = ExitInfo{IP: "192.0.2.2"}
	if err := m.Bind("direct", Binding{Mode: "direct"}); err != nil {
		t.Fatal(err)
	}
	accounts := []BalanceAccount{{UID: "a"}, {UID: "b"}, {UID: "c"}, {UID: "direct"}, {UID: "0-new"}}
	before, err := m.RecentExits("a")
	if err != nil || len(before) != 2 || before[0].IP != "192.0.2.2" || before[1].IP != "192.0.2.1" {
		t.Fatalf("history after reload: %+v, %v", before, err)
	}
	opts := BalanceOptions{Strategy: BalanceReuseIP, DryRun: true}
	preview, err := m.Balance(accounts, opts)
	if err != nil || preview.ReusedIP != 3 || preview.OlderIP != 3 || preview.SkippedDirect != 1 || preview.Changed != 4 {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	if after, err := m.RecentExits("a"); err != nil || !slices.Equal(before, after) || len(m.data.Bindings) != 1 {
		t.Fatalf("preview changed state: %+v, %v", after, err)
	}
	opts.DryRun = false
	result, err := m.Balance(accounts, opts)
	if err != nil || result.ReusedIP != 3 || result.MaxPerProxy != 3 || result.MinPerProxy != 1 {
		t.Fatalf("apply: %+v, %v", result, err)
	}
	for _, uid := range []string{"a", "b", "c"} {
		if m.data.Bindings[uid].ProxyID != match {
			t.Fatalf("lost matched IP for %s: %+v", uid, m.data.Bindings)
		}
	}
	if m.data.Bindings["0-new"].ProxyID != fresh || m.data.Bindings["direct"].Mode != "direct" {
		t.Fatalf("bindings: %+v", m.data.Bindings)
	}
	after, err := m.RecentExits("a")
	if err != nil || len(after) != 2 || after[0].IP != before[1].IP || after[0].FirstSeen != before[1].FirstSeen {
		t.Fatalf("expected upsert, got %+v, %v", after, err)
	}
	if again, err := m.Balance(accounts, opts); err != nil || again.Changed != 0 || again.ReusedIP != 4 {
		t.Fatalf("repeat: %+v, %v", again, err)
	}
}

func TestReuseIPPrefersRecentAndBalancesDuplicateNodes(t *testing.T) {
	m, ids := balanceTestManager(t, 4)
	m.exit[ids[0]] = ExitInfo{IP: "192.0.2.1"}
	m.exit[ids[1]] = ExitInfo{IP: "192.0.2.2"}
	m.exit[ids[2]] = ExitInfo{IP: "192.0.2.2"}
	m.exit[ids[3]] = ExitInfo{IP: "unknown"}
	for _, id := range ids[:2] {
		if err := m.Bind("a", Binding{Mode: "fixed", ProxyID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Unbind("a"); err != nil {
		t.Fatal(err)
	}
	m.data.Bindings["b"] = Binding{Mode: "fixed", ProxyID: ids[1]}
	m.data.Bindings["c"] = Binding{Mode: "fixed", ProxyID: ids[3]}
	accounts := []BalanceAccount{{UID: "a"}, {UID: "b"}, {UID: "c"}}
	got, err := m.Balance(accounts, BalanceOptions{Strategy: BalanceReuseIP})
	if err != nil || got.ReusedIP != 2 || got.OlderIP != 0 || got.UnknownIPProxies != 1 || got.Kept != 2 || m.data.Bindings["a"].ProxyID != ids[2] {
		t.Fatalf("result=%+v bindings=%+v err=%v", got, m.data.Bindings, err)
	}
}

func TestReuseIPSearchesBeyondAccountDetailLimit(t *testing.T) {
	m, ids := balanceTestManager(t, 2)
	if err := m.Bind("a", Binding{Mode: "fixed", ProxyID: ids[1]}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 12; i++ {
		m.setExitLocked(ids[1], ExitInfo{IP: fmt.Sprintf("192.0.2.%d", i), At: time.Now()})
	}
	if err := m.Unbind("a"); err != nil {
		t.Fatal(err)
	}
	if records, err := m.RecentExits("a"); err != nil || len(records) != 10 {
		t.Fatalf("detail: %+v, %v", records, err)
	}
	m.exit[ids[1]] = ExitInfo{IP: "192.0.2.1"}
	got, err := m.Balance([]BalanceAccount{{UID: "a"}}, BalanceOptions{Strategy: BalanceReuseIP})
	if err != nil || got.OlderIP != 1 || m.data.Bindings["a"].ProxyID != ids[1] {
		t.Fatalf("result=%+v err=%v", got, err)
	}
}

func TestReuseIPReadFailurePreservesBindings(t *testing.T) {
	dir := t.TempDir()
	m := testManager(t, filepath.Join(dir, "proxy-pool.json"))
	id := addProxy(t, m, "http://test.example:8080")
	m.health[id] = health{status: "healthy"}
	m.exit[id] = ExitInfo{IP: "192.0.2.1"}
	if err := os.WriteFile(filepath.Join(dir, "proxy-pool-exits.sqlite"), []byte("invalid database"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := m.Balance([]BalanceAccount{{UID: "a"}}, BalanceOptions{Strategy: BalanceReuseIP})
	if err == nil || len(m.data.Bindings) != 0 {
		t.Fatalf("expected read failure, got %v, bindings=%+v", err, m.data.Bindings)
	}
}
