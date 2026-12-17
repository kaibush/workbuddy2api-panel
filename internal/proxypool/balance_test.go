package proxypool

import (
	"fmt"
	"testing"
)

func balanceTestManager(t *testing.T, count int) (*Manager, []string) {
	t.Helper()
	m := newLoginTestManager(t)
	ids := make([]string, 0, count)
	for i := 0; i < count; i++ {
		res, err := m.Import(fmt.Sprintf("http://127.0.0.1:%d", 20000+i))
		if err != nil || len(res) != 1 || res[0].ID == "" {
			t.Fatalf("import %d: %+v, %v", i, res, err)
		}
		ids = append(ids, res[0].ID)
		m.health[res[0].ID] = health{status: "healthy"}
	}
	return m, ids
}

func boundCounts(m *Manager) map[string]int {
	out := map[string]int{}
	for _, b := range m.Snapshot().Bindings {
		if b.Mode == "fixed" {
			out[b.ProxyID]++
		}
	}
	return out
}

func TestBalanceFillPreservesHealthyAndReplacesUnavailable(t *testing.T) {
	m, ids := balanceTestManager(t, 3)
	m.health[ids[2]] = health{status: "unhealthy"}
	m.data.Bindings["a"] = Binding{Mode: "fixed", ProxyID: ids[0]}
	m.data.Bindings["b"] = Binding{Mode: "fixed", ProxyID: ids[2]}
	m.data.Bindings["d"] = Binding{Mode: "direct"}
	accounts := []BalanceAccount{{UID: "a", Realm: "cn"}, {UID: "b", Realm: "cn"}, {UID: "c", Realm: "global"}, {UID: "d", Realm: "cn"}}

	preview, err := m.Balance(accounts, BalanceOptions{Strategy: BalanceFill, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Changed != 2 || preview.Kept != 1 || preview.SkippedDirect != 1 || m.data.Bindings["b"].ProxyID != ids[2] {
		t.Fatalf("preview=%+v bindings=%+v", preview, m.data.Bindings)
	}
	result, err := m.Balance(accounts, BalanceOptions{Strategy: BalanceFill})
	if err != nil {
		t.Fatal(err)
	}
	bindings := m.Snapshot().Bindings
	if result.Changed != 2 || bindings["a"].ProxyID != ids[0] || bindings["d"].Mode != "direct" {
		t.Fatalf("result=%+v bindings=%+v", result, bindings)
	}
	if bindings["b"].ProxyID == ids[2] || bindings["c"].ProxyID == ids[2] {
		t.Fatalf("unavailable proxy reused: %+v", bindings)
	}
}

func TestBalanceRebalanceUsesMinimalMovesAndEvenCounts(t *testing.T) {
	m, ids := balanceTestManager(t, 3)
	accounts := make([]BalanceAccount, 0, 7)
	for i := 0; i < 7; i++ {
		uid := fmt.Sprintf("u%d", i)
		accounts = append(accounts, BalanceAccount{UID: uid, Realm: map[bool]string{true: "cn", false: "global"}[i%2 == 0]})
		m.data.Bindings[uid] = Binding{Mode: "fixed", ProxyID: ids[0]}
	}
	result, err := m.Balance(accounts, BalanceOptions{Strategy: BalanceRebalance})
	if err != nil {
		t.Fatal(err)
	}
	counts := boundCounts(m)
	if result.Changed != 4 || result.MinPerProxy != 2 || result.MaxPerProxy != 3 || counts[ids[0]] != 3 || counts[ids[1]] != 2 || counts[ids[2]] != 2 {
		t.Fatalf("result=%+v counts=%+v", result, counts)
	}
}

func TestPickForLoginUsesLeastBoundHealthyProxy(t *testing.T) {
	m, ids := balanceTestManager(t, 3)
	m.data.Bindings["a"] = Binding{Mode: "fixed", ProxyID: ids[0]}
	m.data.Bindings["b"] = Binding{Mode: "fixed", ProxyID: ids[0]}
	m.data.Bindings["c"] = Binding{Mode: "fixed", ProxyID: ids[1]}
	for i := 0; i < 20; i++ {
		if got := m.PickForLogin(); got != ids[2] {
			t.Fatalf("PickForLogin()=%s want least-bound %s", got, ids[2])
		}
	}
}
