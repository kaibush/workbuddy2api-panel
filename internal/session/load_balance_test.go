package session

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestLeastLoadedDistributesEvenly(t *testing.T) {
	uids := make([]string, 0, 20)
	loads := make([]AccountLoad, 0, 20)
	for idx := 0; idx < 20; idx++ {
		uid := fmt.Sprintf("acct-%02d", idx)
		uids = append(uids, uid)
		loads = append(loads, AccountLoad{UID: uid, InFlightLimit: 3})
	}

	r := New(Config{
		TTL:            10 * time.Minute,
		ActiveWindow:   5 * time.Minute,
		AssignStrategy: AssignLeastLoaded,
		Available:      func() []string { return uids },
		LoadForModel:   func(string) []AccountLoad { return loads },
	})

	for idx := 0; idx < 60; idx++ {
		uid, ok := r.ResolveForModel(fmt.Sprintf("sess-%03d", idx), "deepseek")
		if !ok || uid == "" {
			t.Fatalf("session %d resolve failed", idx)
		}
	}

	counts := r.ActiveSessionCounts()
	if len(counts) != 20 {
		t.Fatalf("active accounts = %d, want 20", len(counts))
	}
	for uid, count := range counts {
		if count != 3 {
			t.Fatalf("account %s active sessions = %d, want 3", uid, count)
		}
	}
}

func TestLeastLoadedRespectsInFlightTokensAndProxy(t *testing.T) {
	uids := []string{"a1", "a2", "a3"}
	loads := []AccountLoad{
		{UID: "a1", InFlight: 1, InFlightLimit: 2, WindowTokens: 100_000, ProxyID: "p1"},
		{UID: "a2", InFlight: 0, InFlightLimit: 2, WindowTokens: 100_000, ProxyID: "p1"},
		{UID: "a3", InFlight: 0, InFlightLimit: 2, WindowTokens: 100_000, ProxyID: "p2"},
	}

	r := New(Config{
		TTL:            10 * time.Minute,
		ActiveWindow:   5 * time.Minute,
		AssignStrategy: AssignLeastLoaded,
		Available:      func() []string { return uids },
		LoadForModel:   func(string) []AccountLoad { return loads },
	})

	// a1 在途=1（占代理 p1），a2 同在代理 p1，a3 在空闲代理 p2 -> 必须选 a3。
	uid, ok := r.ResolveForModel("new-sess", "m1")
	if !ok || uid != "a3" {
		t.Fatalf("got %q ok=%v, want a3", uid, ok)
	}
}

func TestSoftCapProtectsHotSessionAndMigratesColdSession(t *testing.T) {
	uids := []string{"hot", "light"}
	loads := []AccountLoad{
		{UID: "hot", InFlightLimit: 3, WindowTokens: 5_000_000},
		{UID: "light", InFlightLimit: 3, WindowTokens: 100_000},
	}

	r := New(Config{
		TTL:            15 * time.Minute,
		ActiveWindow:   5 * time.Minute,
		AssignStrategy: AssignLeastLoaded,
		SoftCapRatio:   1.5,
		Available:      func() []string { return uids },
		LoadForModel:   func(string) []AccountLoad { return loads },
	})

	// 热会话（刚刚活跃）：即便 hot 超软水位，也不得切走，必须保住前缀缓存。
	r.Bind("hot-sess", "hot")
	if uid, ok := r.ResolveForModel("hot-sess", "m1"); !ok || uid != "hot" {
		t.Fatalf("hot session migrated unexpectedly to %q", uid)
	}

	// 温/冷会话（超过 active_window 但未过 TTL）：hot 超软水位时平滑迁往 light，并把 hot 保留在 MRU。
	r.mu.Lock()
	r.entries["cold-sess"] = entry{uids: []string{"hot"}, lastActive: time.Now().Add(-7 * time.Minute)}
	r.mu.Unlock()

	uid, ok := r.ResolveForModel("cold-sess", "m1")
	if !ok || uid != "light" {
		t.Fatalf("cold session got %q ok=%v, want light", uid, ok)
	}
	r.mu.RLock()
	mru := append([]string(nil), r.entries["cold-sess"].uids...)
	r.mu.RUnlock()
	if len(mru) != 2 || mru[0] != "light" || mru[1] != "hot" {
		t.Fatalf("expected MRU [light hot], got %v", mru)
	}
}

func TestSetPolicyHotUpdatesAndConcurrentResolve(t *testing.T) {
	uids := make([]string, 0, 10)
	loads := make([]AccountLoad, 0, 10)
	for idx := 0; idx < 10; idx++ {
		uid := fmt.Sprintf("u%d", idx)
		uids = append(uids, uid)
		loads = append(loads, AccountLoad{UID: uid, InFlightLimit: 3})
	}

	r := New(Config{
		TTL:          30 * time.Minute,
		Available:    func() []string { return uids },
		LoadForModel: func(string) []AccountLoad { return loads },
	})
	r.SetPolicy(Policy{
		TTL:            8 * time.Minute,
		AssignStrategy: AssignLeastLoaded,
		ActiveWindow:   4 * time.Minute,
		SoftCapRatio:   1.8,
	})

	var wg sync.WaitGroup
	for idx := 0; idx < 40; idx++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if uid, ok := r.ResolveForModel(fmt.Sprintf("concurrent-%d", n), "m1"); !ok || uid == "" {
				t.Errorf("concurrent resolve %d failed", n)
			}
		}(idx)
	}
	wg.Wait()

	counts := r.ActiveSessionCounts()
	for uid, count := range counts {
		if count != 4 {
			t.Fatalf("concurrent balanced count for %s = %d, want 4", uid, count)
		}
	}
}
