package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

func conservativeRestrictionPolicy() RestrictionPolicy {
	return RestrictionPolicy{WaveMin: 3, DisableWaveScale: true, HoldBase: 5 * time.Minute, HoldMax: 30 * time.Minute}
}

func TestRestrictionPolicyFixedThresholdAndBackoff(t *testing.T) {
	p := conservativeRestrictionPolicy()
	var g restrictionGate
	for i, want := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		for _, uid := range []string{"a", "a", "b"} {
			if g.noteWithPolicy("global", uid, time.Hour, 340, p) {
				t.Fatal("duplicates must not reach fixed threshold 3")
			}
		}
		if !g.noteWithPolicy("global", "c", time.Hour, 340, p) {
			t.Fatalf("wave %d must trigger at 3 accounts despite large pool", i)
		}
		if d := g.remaining("global"); d > want || d < want-time.Second {
			t.Fatalf("wave %d hold=%v want ~%v", i, d, want)
		}
		g.m["global"].until = time.Time{} // 模拟到期；不清除连续触发计数。
	}
	if d := g.remaining("cn"); d != 0 {
		t.Fatalf("another realm must remain available: %v", d)
	}
}

func TestRestrictionPolicyFixedDurationAndTotalCap(t *testing.T) {
	for _, hold := range []time.Duration{time.Hour, time.Minute, 0} {
		var g restrictionGate
		p := RestrictionPolicy{WaveMin: 1, DisableWaveScale: true, HoldBase: 15 * time.Minute, HoldMax: 15 * time.Minute}
		for i := 0; i < 3; i++ {
			triggered := g.noteWithPolicy("cn", "a", hold, 99, p)
			want := min(hold, p.HoldBase)
			if triggered != (hold > 0) {
				t.Fatalf("hold=%v triggered=%v", hold, triggered)
			}
			if d := g.remaining("cn"); d > want || (want > 0 && d < want-time.Second) {
				t.Fatalf("fixed duration/cap: got %v want ~%v", d, want)
			}
			if hold > 0 {
				g.m["cn"].until = time.Time{}
			}
		}
	}
}

func TestRestrictionPolicyWindowAndCalmReset(t *testing.T) {
	p := conservativeRestrictionPolicy()
	p.WaveWindow = time.Minute
	p.CalmReset = 2 * time.Minute
	var g restrictionGate
	g.noteWithPolicy("cn", "old", time.Hour, 99, p)
	g.m["cn"].hits["old"] = time.Now().Add(-2 * time.Minute)
	for _, uid := range []string{"a", "b"} {
		if g.noteWithPolicy("cn", uid, time.Hour, 99, p) {
			t.Fatal("expired restriction must not count")
		}
	}
	g.noteWithPolicy("cn", "c", time.Hour, 99, p)
	st := g.m["cn"]
	st.until = time.Time{}
	st.streak = 4
	st.last = time.Now().Add(-3 * time.Minute)
	for _, uid := range []string{"d", "e", "f"} {
		g.noteWithPolicy("cn", uid, time.Hour, 99, p)
	}
	if st.streak != 1 {
		t.Fatalf("calm period must reset backoff, streak=%d", st.streak)
	}
	st.until = time.Time{}
	st.last = time.Now().Add(-time.Hour)
	p.DisableCalmReset = true
	for _, uid := range []string{"g", "h", "i"} {
		g.noteWithPolicy("cn", uid, time.Hour, 99, p)
	}
	if st.streak != 2 {
		t.Fatal("disabled calm reset must preserve backoff")
	}
	// 手动解除后恢复首次暂停。
	g.release()
	for _, uid := range []string{"j", "k", "l"} {
		g.noteWithPolicy("cn", uid, time.Hour, 99, p)
	}
	if st.streak != 1 || g.remaining("cn") > p.HoldBase {
		t.Fatal("manual release must clear backoff")
	}
}

func TestRestrictionInFlightFailuresPreservePause(t *testing.T) {
	var g restrictionGate
	p := conservativeRestrictionPolicy()
	for _, uid := range []string{"a", "b", "c"} {
		g.noteWithPolicy("cn", uid, time.Hour, 99, p)
	}
	st := g.m["cn"]
	until, streak := st.until, st.streak
	// 暂停期间即使策略/总上限更短，在途错误也不得重新计算截止时间。
	p.HoldBase, p.HoldMax = time.Second, time.Second
	for i := 0; i < 20; i++ {
		if g.noteWithPolicy("cn", fmt.Sprint(i), time.Second, 99, p) {
			t.Fatal("in-flight failure must not trigger another wave during pause")
		}
	}
	if !st.until.Equal(until) || st.streak != streak || len(st.hits) != 0 {
		t.Fatalf("active pause changed: %+v", st)
	}
}

func TestChatUsesConfiguredRestrictionPolicy(t *testing.T) {
	calls := 0
	up := newFakeUpstream(t, func(string) (int, string, bool) {
		calls++
		return 403, restrictBody, false
	})
	accounts := make([]*auth.Auth, 6)
	for i := range accounts {
		accounts[i] = &auth.Auth{UID: fmt.Sprint(i), AccessToken: fmt.Sprint(i), ExpiresAt: 9999999999}
	}
	h := NewHandler(Config{Pool: testPoolWith(accounts...), Upstream: up, RestrictionHold: 30 * time.Minute, RestrictionPolicy: conservativeRestrictionPolicy()})
	for i := 1; i <= 3; i++ {
		postChatModel(h, "glm-5.2")
		if calls != i {
			t.Fatal("each restricted request must stop rotation")
		}
	}
	rec := postChatModel(h, "glm-5.2")
	if calls != 3 || rec.Code != 503 || rec.Header().Get("Retry-After") != "300" || !strings.Contains(rec.Body.String(), "account_restricted_hold") {
		t.Fatalf("expected 5-minute local hold after 3 failures: calls=%d code=%d headers=%v body=%s", calls, rec.Code, rec.Header(), rec.Body)
	}
}

func TestRestrictionSettingsHotSwapAndStatus(t *testing.T) {
	h := NewHandler(Config{RestrictionHold: 30 * time.Minute, RestrictionPolicy: RestrictionPolicy{WaveMin: 2, WaveDiv: 10}})
	acct := &auth.Auth{UID: "a"}
	h.SetRestrictionSettings(15*time.Minute, RestrictionPolicy{WaveMin: 1, DisableWaveScale: true, HoldBase: 5 * time.Minute, HoldMax: 30 * time.Minute, DisableCalmReset: true})
	if !h.noteRestriction(acct, upstream.ErrAccountFault, restrictBody) {
		t.Fatal("restriction was not recognised")
	}
	status := h.RestrictionStatus()
	cn := status.Realms["cn"]
	if status.HoldSeconds != 900 || status.WaveMin != 1 || status.WaveDiv != 0 || !status.WaveScaleDisabled || !status.CalmResetDisabled || !cn.Paused || cn.RemainingSeconds > 300 || cn.Threshold != 1 {
		t.Fatalf("status=%+v", status)
	}
}
