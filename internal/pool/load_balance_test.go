package pool

import (
	"fmt"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
)

func TestRoundRobinAdvancesPastCooledCursor(t *testing.T) {
	p := strategyPool(t, "u1", "u2", "u3", "u4")
	p.SetStrategy(StrategyRoundRobin)

	first := p.Pick()
	if first == nil || first.UID != "u1" {
		t.Fatalf("first pick = %v, want u1", first)
	}
	time.Sleep(minPickGap + 2*time.Millisecond)

	second := p.Pick()
	if second == nil || second.UID != "u2" {
		t.Fatalf("second pick = %v, want u2", second)
	}

	// u2 进入冷却后，下一跳必须顺延到有序后继 u3，而不是回环头 u1。
	p.Cooldown("u2", CoolSoft, time.Hour, "test")
	time.Sleep(minPickGap + 2*time.Millisecond)

	third := p.Pick()
	if third == nil || third.UID != "u3" {
		t.Fatalf("third pick after u2 cooled = %v, want u3", third)
	}
}

func TestLeastLoadedSkipsTop5AndBalancesByLoad(t *testing.T) {
	uids := make([]string, 0, 12)
	for idx := 0; idx < 12; idx++ {
		uids = append(uids, fmt.Sprintf("u%02d", idx))
	}
	p := strategyPool(t, uids...)
	p.SetStrategy(StrategyLeastLoaded)
	p.SetBalanceWindow(time.Hour)

	// 前 11 个号全部有在途或高窗口 token，仅最后一个 u11（远在 top5 之外）为空载。
	for idx := 0; idx < 11; idx++ {
		uid := fmt.Sprintf("u%02d", idx)
		p.NoteModelCost(uid, "m-test", 1.0, 2_000_000)
		p.Acquire(uid)
	}
	p.NoteModelCost("u11", "m-test", 1.0, 10_000)

	picked := p.PickExcludingForModel(nil, "m-test")
	if picked == nil || picked.UID != "u11" {
		t.Fatalf("least_loaded picked = %v, want u11", picked)
	}
}

func TestAccountLoadsForModelRealmFiltersFloorAndTier(t *testing.T) {
	p := New("")
	auth.SetGlobalEnabled(true)
	t.Cleanup(func() { auth.SetGlobalEnabled(true) })
	for _, spec := range []struct {
		uid     string
		domain  string
		credits int64
	}{
		{"cn-free", "www.codebuddy.cn", 50},
		{"cn-paid", "www.codebuddy.cn", 5000},
		{"cn-floor", "www.codebuddy.cn", 20},
		{"gl-1", "www.workbuddy.ai", 5000},
	} {
		p.Add(&auth.Auth{
			UID:          spec.uid,
			Domain:       spec.domain,
			AccessToken:  "at-" + spec.uid,
			RefreshToken: "rt",
			ExpiresAt:    time.Now().Add(time.Hour).Unix(),
		})
		p.SetCredits(spec.uid, spec.credits, spec.credits)
	}
	p.SetCreditFloor(100)
	p.SetBalanceWindow(time.Hour)

	p.NoteModelCost("cn-free", "m-mix", 0, 100_000)
	p.NoteModelCost("cn-paid", "m-mix", 1.0, 500_000)
	p.NoteModelCost("cn-floor", "m-mix", 1.0, 0)

	loads := p.AccountLoadsForModelRealm("m-mix", "cn")
	if len(loads) != 1 || loads[0].UID != "cn-free" {
		t.Fatalf("expected only tier-0 free cn account, got %+v", loads)
	}

	// 仅收费模型且无免费层时，保底触底号 cn-floor 必须被排除。
	p.NoteModelCost("cn-free", "m-paid", 1.0, 100_000)
	p.NoteModelCost("cn-paid", "m-paid", 1.0, 200_000)
	p.NoteModelCost("cn-floor", "m-paid", 1.0, 50_000)
	paidLoads := p.AccountLoadsForModelRealm("m-paid", "cn")
	if len(paidLoads) != 1 || paidLoads[0].UID != "cn-paid" {
		t.Fatalf("expected only non-floor cn-paid, got %+v", paidLoads)
	}
}
