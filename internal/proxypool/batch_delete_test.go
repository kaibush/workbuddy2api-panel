package proxypool

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestBatchDeleteForceUnbindsAccountsAndRealms(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy-pool.json")
	m, err := New(path, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	res, err := m.Import("http://127.0.0.1:18081\nhttp://127.0.0.1:18082\nhttp://127.0.0.1:18083")
	if err != nil || len(res) != 3 {
		t.Fatalf("import: %+v err=%v", res, err)
	}
	p1, p2, p3 := res[0].ID, res[1].ID, res[2].ID

	// 设置出口画像，便于验证 region 绑定与地区批量删。
	m.mu.Lock()
	m.exit[p1] = ExitInfo{CountryCode: "HK", Country: "中国香港"}
	m.exit[p2] = ExitInfo{CountryCode: "HK", Country: "中国香港"}
	m.exit[p3] = ExitInfo{CountryCode: "US", Country: "美国"}
	m.mu.Unlock()

	if err := m.Bind("u-fixed", Binding{Mode: "fixed", ProxyID: p1}); err != nil {
		t.Fatal(err)
	}
	if err := m.BindAutoRegionProxy("u-region", "HK", p1); err != nil {
		t.Fatal(err)
	}
	if err := m.Bind("u-direct", Binding{Mode: "direct"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Bind("u-other", Binding{Mode: "fixed", ProxyID: p3}); err != nil {
		t.Fatal(err)
	}
	if err := m.BindRealm("cn", Binding{Mode: "fixed", ProxyID: p1}); err != nil {
		t.Fatal(err)
	}
	if err := m.BindRealm("global", Binding{Mode: "direct"}); err != nil {
		t.Fatal(err)
	}

	// Unbind=false 时跳过已绑定节点，只删未绑定节点。
	drySkip, err := m.BatchDelete(BatchDeleteOptions{IDs: []string{p1, p2, "missing"}, Unbind: false, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if drySkip.Matched != 2 || drySkip.Deleted != 1 || drySkip.SkippedBound != 1 || drySkip.NotFound != 1 || drySkip.Remaining != 2 {
		t.Fatalf("unexpected drySkip: %+v", drySkip)
	}

	// DryRun 不修改内存与磁盘。
	if snap := m.Snapshot(); len(snap.Proxies) != 3 || snap.Bindings["u-fixed"].ProxyID != p1 || snap.Realms["cn"].ProxyID != p1 {
		t.Fatalf("dry run mutated state: %+v", snap)
	}

	// Unbind=true 预览 p1 应统计 2 个账号（fixed + region）和 cn 分区默认。
	preview, err := m.BatchDelete(BatchDeleteOptions{IDs: []string{p1}, Unbind: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if preview.Deleted != 1 || preview.UnboundAccounts != 2 || !reflect.DeepEqual(preview.UnboundRealms, []string{"cn"}) || preview.Remaining != 2 {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	// 执行强制删除 p1。
	got, err := m.BatchDelete(BatchDeleteOptions{IDs: []string{p1}, Unbind: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Deleted != 1 || got.UnboundAccounts != 2 || !reflect.DeepEqual(got.UnboundRealms, []string{"cn"}) || got.Remaining != 2 {
		t.Fatalf("unexpected delete result: %+v", got)
	}

	// 重载磁盘确认落盘完整：u-fixed/u-region 与 cn 默认已解绑，u-direct/u-other/global 保留。
	reloaded, err := New(path, nil, nil)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	defer reloaded.Close()
	snap := reloaded.Snapshot()
	if len(snap.Proxies) != 2 {
		t.Fatalf("proxies after reload = %d, want 2", len(snap.Proxies))
	}
	if _, ok := snap.Bindings["u-fixed"]; ok {
		t.Fatalf("u-fixed should be unbound: %+v", snap.Bindings)
	}
	if _, ok := snap.Bindings["u-region"]; ok {
		t.Fatalf("u-region should be unbound: %+v", snap.Bindings)
	}
	if snap.Bindings["u-direct"].Mode != "direct" || snap.Bindings["u-other"].ProxyID != p3 {
		t.Fatalf("unrelated bindings damaged: %+v", snap.Bindings)
	}
	if _, ok := snap.Realms["cn"]; ok {
		t.Fatalf("cn realm default should be unbound: %+v", snap.Realms)
	}
	if snap.Realms["global"].Mode != "direct" {
		t.Fatalf("global realm default damaged: %+v", snap.Realms)
	}
}

func TestBatchDeleteScopes(t *testing.T) {
	m, err := New("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	res, err := m.Import("http://127.0.0.1:18101\nhttp://127.0.0.1:18102\nhttp://127.0.0.1:18103\nhttp://127.0.0.1:18104")
	if err != nil || len(res) != 4 {
		t.Fatalf("import: %+v err=%v", res, err)
	}
	pBad, pDisabled, pHK, pUnknown := res[0].ID, res[1].ID, res[2].ID, res[3].ID

	disabled := false
	if err := m.Update(pDisabled, Input{Enabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.health[pBad] = health{status: "unhealthy"}
	m.health[pHK] = health{status: "healthy"}
	m.exit[pHK] = ExitInfo{CountryCode: "HK", Country: "中国香港"}
	m.mu.Unlock()

	if err := m.Bind("u1", Binding{Mode: "fixed", ProxyID: pBad}); err != nil {
		t.Fatal(err)
	}
	if err := m.Bind("u2", Binding{Mode: "fixed", ProxyID: pHK}); err != nil {
		t.Fatal(err)
	}

	// 1) 删除异常代理
	rUnhealthy, err := m.BatchDelete(BatchDeleteOptions{Scope: "unhealthy", Unbind: true})
	if err != nil {
		t.Fatal(err)
	}
	if rUnhealthy.Deleted != 1 || rUnhealthy.UnboundAccounts != 1 || rUnhealthy.Remaining != 3 {
		t.Fatalf("unhealthy delete: %+v", rUnhealthy)
	}

	// 2) 删除已停用代理
	rDisabled, err := m.BatchDelete(BatchDeleteOptions{Scope: "disabled", Unbind: true})
	if err != nil {
		t.Fatal(err)
	}
	if rDisabled.Deleted != 1 || rDisabled.Remaining != 2 {
		t.Fatalf("disabled delete: %+v", rDisabled)
	}

	// 3) 按未知地区删除
	rUnknown, err := m.BatchDelete(BatchDeleteOptions{Scope: "region", Region: "__unknown__", Unbind: true})
	if err != nil {
		t.Fatal(err)
	}
	if rUnknown.Deleted != 1 || rUnknown.DeletedIDs[0] != pUnknown || rUnknown.Remaining != 1 {
		t.Fatalf("unknown region delete: %+v", rUnknown)
	}

	// 4) 一键清空全部
	rAll, err := m.BatchDelete(BatchDeleteOptions{Scope: "all", Unbind: true})
	if err != nil {
		t.Fatal(err)
	}
	if rAll.Deleted != 1 || rAll.UnboundAccounts != 1 || rAll.Remaining != 0 {
		t.Fatalf("all delete: %+v", rAll)
	}
	if snap := m.Snapshot(); len(snap.Proxies) != 0 || len(snap.Bindings) != 0 {
		t.Fatalf("pool should be empty: %+v", snap)
	}
}

func TestBatchDeleteValidation(t *testing.T) {
	m, err := New("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	for _, tc := range []BatchDeleteOptions{
		{},
		{Scope: "ids"},
		{Scope: "bogus"},
		{Scope: "region"},
		{Scope: "all", IDs: []string{"x"}},
	} {
		if _, err := m.BatchDelete(tc); err == nil {
			t.Errorf("expected error for %+v", tc)
		}
	}
}
