package triage

import (
	"fmt"
	"testing"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/fingerprint"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/logs"
)

var deployAt = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func burst(n int, start time.Time, every time.Duration, level, msg, stack string, users int) []logs.Entry {
	out := make([]logs.Entry, n)
	for i := range out {
		u := ""
		if users > 0 {
			u = fmt.Sprintf("u%d", i%users)
		}
		out[i] = logs.Entry{Time: start.Add(time.Duration(i) * every), Service: "orders", Level: level, Message: msg, Stack: stack, UserID: u}
	}
	return out
}

const stackA = "goroutine 1 [running]:\nshop/internal/pricing.Apply()\n\t/app/internal/pricing/discount.go:10 +0x1\n"
const stackB = "goroutine 1 [running]:\nshop/internal/store.Save()\n\t/app/internal/store/orders.go:22 +0x1\n"
const stackC = "goroutine 1 [running]:\nshop/internal/inventory.Get()\n\t/app/internal/inventory/client.go:5 +0x1\n"

func newTracker(crit string) *Tracker {
	tr := NewTracker("orders", crit, deployAt, DefaultPolicy(), fingerprint.Options{})
	var base []logs.Entry
	base = append(base, burst(30, deployAt.Add(-30*time.Minute), time.Minute, "error", "timeout calling inventory after 3000ms", stackC, 0)...)
	base = append(base, burst(6, deployAt.Add(-30*time.Minute), 5*time.Minute, "error", "deadlock detected on order 42", stackB, 0)...)
	tr.SetBaseline(base, 30*time.Minute)
	return tr
}

func TestClassifyNewRegressedExisting(t *testing.T) {
	tr := newTracker(Critical)
	now := deployAt.Add(10 * time.Minute)
	tr.Add(burst(10, deployAt, time.Minute, "error", "timeout calling inventory after 2500ms", stackC, 0)) // same rate: existing
	tr.Add(burst(60, deployAt, 10*time.Second, "error", "deadlock detected on order 77", stackB, 0))       // 6/min vs 0.2/min: regressed
	tr.Add(burst(300, deployAt, 2*time.Second, "panic", "nil pointer dereference", stackA, 120))           // new panic
	tr.Add(burst(3, deployAt, time.Minute, "error", "rare one-off", "", 0))                                // below noise floor
	got := tr.Evaluate(now)
	if len(got) != 3 {
		t.Fatalf("want 3 issues, got %d", len(got))
	}
	want := []struct {
		status Status
		prio   string
	}{{New, P0}, {Regressed, P1}, {Existing, ""}}
	for i, w := range want {
		if got[i].Status != w.status || got[i].Priority != w.prio {
			t.Errorf("issue %d (%s): status=%s prio=%q, want %s %q; reasons=%v", i, got[i].Title, got[i].Status, got[i].Priority, w.status, w.prio, got[i].Reasons)
		}
	}
	if got[0].AffectedUsers != 120 || got[0].Level != "panic" {
		t.Errorf("new issue: %+v", got[0])
	}
}

func TestPriorityDependsOnCriticality(t *testing.T) {
	cases := []struct {
		crit, level string
		n           int
		every       time.Duration
		users       int
		want        string
	}{
		{Critical, "error", 300, 2 * time.Second, 0, P0}, // 30/min on critical
		{Normal, "error", 300, 2 * time.Second, 0, P1},   // same volume, normal service
		{Normal, "error", 60, 10 * time.Second, 0, P1},   // 6/min
		{Normal, "error", 20, 30 * time.Second, 0, P2},   // 2/min
		{Normal, "error", 20, 30 * time.Second, 15, P1},  // few errors but many users
		{Low, "error", 300, 2 * time.Second, 0, P2},      // capped
		{Normal, "panic", 20, 30 * time.Second, 0, P2},   // crash rule only for critical services
		{Critical, "panic", 6, 30 * time.Second, 0, P0},  // crash on critical
	}
	for i, c := range cases {
		tr := NewTracker("orders", c.crit, deployAt, DefaultPolicy(), fingerprint.Options{})
		tr.Add(burst(c.n, deployAt, c.every, c.level, "boom", stackA, c.users))
		got := tr.Evaluate(deployAt.Add(10 * time.Minute))
		if len(got) != 1 || got[0].Priority != c.want {
			t.Errorf("case %d: got %v, want %s (%v)", i, got[0].Priority, c.want, got[0].Reasons)
		}
	}
}

func TestEntriesBeforeDeployIgnored(t *testing.T) {
	tr := NewTracker("orders", Normal, deployAt, DefaultPolicy(), fingerprint.Options{})
	tr.Add(burst(10, deployAt.Add(-time.Hour), time.Minute, "error", "old", "", 0))
	if got := tr.Evaluate(deployAt.Add(time.Minute)); len(got) != 0 {
		t.Fatalf("got %d issues", len(got))
	}
}
