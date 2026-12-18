package demo

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/watcher"
)

// TestEndToEnd runs the whole watch on the demo data and checks every decision.
func TestEndToEnd(t *testing.T) {
	at := DefaultTime
	w, mem := Watcher(at, nil)
	rep, err := w.Run(context.Background(), Deploy(at), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Verdict != watcher.RollbackRecommended {
		t.Fatalf("verdict = %s", rep.Verdict)
	}
	if rep.Rollback == nil || !strings.Contains(rep.Rollback.Action, "v2.13.4") {
		t.Fatalf("rollback = %+v", rep.Rollback)
	}
	byFile := map[string]*triage.Issue{}
	for _, is := range rep.Issues {
		if len(is.Signature.Frames) > 0 {
			byFile[is.Signature.Frames[0].File] = is
		}
	}
	type want struct {
		status         triage.Status
		prio           string
		assignee, team string
		confidence     string
		ticketed       bool
	}
	cases := map[string]want{
		"internal/pricing/discount.go": {triage.New, "P0", "asha", "pricing", "high", true},
		"internal/store/orders.go":     {triage.Regressed, "P1", "marco", "checkout", "high", true},
		"internal/api/handlers.go":     {triage.New, "P1", "lena", "checkout", "high", true},
		"internal/notify/email.go":     {triage.New, "P2", "tom", "growth", "medium", true},
		"internal/inventory/client.go": {triage.Existing, "", "", "", "", false},
	}
	for file, w := range cases {
		is := byFile[file]
		if is == nil {
			t.Errorf("%s: no issue", file)
			continue
		}
		if is.Status != w.status || is.Priority != w.prio {
			t.Errorf("%s: %s %q, want %s %q (%v)", file, is.Status, is.Priority, w.status, w.prio, is.Reasons)
		}
		if !w.ticketed {
			if is.Assignment != nil || len(is.Tickets) != 0 {
				t.Errorf("%s: existing issue should not be ticketed", file)
			}
			continue
		}
		a := is.Assignment
		if a == nil || a.Assignee != w.assignee || a.Team != w.team || a.Confidence != w.confidence {
			t.Errorf("%s: assignment %+v, want %s/%s/%s", file, a, w.assignee, w.team, w.confidence)
		}
		if len(is.Tickets) != 1 {
			t.Errorf("%s: tickets %v", file, is.Tickets)
		}
	}
	if len(mem.Opened) != 4 {
		t.Errorf("opened %d tickets, want 4: %v", len(mem.Opened), mem.Opened)
	}
	// The slot validation error starts as a P2 and is raised to P1 once it ramps up.
	if len(mem.Updates) != 1 || !strings.Contains(mem.Updates[0], "P2 to P1") {
		t.Errorf("updates = %v", mem.Updates)
	}
}

func TestTranscript(t *testing.T) {
	var buf bytes.Buffer
	if _, err := Run(context.Background(), &buf, false); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, s := range []string{"rollback recommended", "P0 new", "suggested owner asha", "Verdict: rollback_recommended"} {
		if !strings.Contains(out, s) {
			t.Errorf("transcript missing %q:\n%s", s, out)
		}
	}
}
