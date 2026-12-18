package rollback

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
)

func TestDecide(t *testing.T) {
	d := deploy.Deploy{Version: "v2", PreviousVersion: "v1", Strategy: "blue-green"}
	p0 := &triage.Issue{Status: triage.New, Priority: "P0", Title: "crash"}
	p1 := &triage.Issue{Status: triage.New, Priority: "P1", Title: "slow"}
	regressedP0 := &triage.Issue{Status: triage.Regressed, Priority: "P0", Title: "old"}
	now := time.Now()

	if Decide(Policy{Mode: "off"}, d, []*triage.Issue{p0}, now) != nil {
		t.Fatal("off mode must not advise")
	}
	if Decide(Policy{Mode: "recommend"}, d, []*triage.Issue{p1, regressedP0}, now) != nil {
		t.Fatal("only new issues at the threshold count")
	}
	a := Decide(Policy{Mode: "recommend"}, d, []*triage.Issue{p1, p0}, now)
	if a == nil || !strings.Contains(a.Action, "previous environment running v1") || a.Target != "v1" {
		t.Fatalf("advice %+v", a)
	}
	if Decide(Policy{Mode: "recommend", MinPriority: "P1"}, d, []*triage.Issue{p1}, now) == nil {
		t.Fatal("P1 threshold should trigger on a P1")
	}
	d.Strategy = "canary"
	if a := Decide(Policy{Mode: "recommend"}, d, []*triage.Issue{p0}, now); !strings.Contains(a.Action, "canary") {
		t.Fatalf("canary action %q", a.Action)
	}
}

func TestExecuteCallsHookOnlyInAutoMode(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer srv.Close()
	a := &Advice{Recommended: true}
	if err := Execute(context.Background(), Policy{Mode: "recommend", HookURL: srv.URL}, deploy.Deploy{}, a, nil); err != nil || calls != 0 || a.Executed {
		t.Fatalf("recommend mode called hook: %d %v", calls, err)
	}
	if err := Execute(context.Background(), Policy{Mode: "auto", HookURL: srv.URL}, deploy.Deploy{}, a, nil); err != nil || calls != 1 || !a.Executed {
		t.Fatalf("auto mode: calls=%d executed=%v err=%v", calls, a.Executed, err)
	}
}
