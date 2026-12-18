// Package rollback decides when a deploy should be rolled back, and can call
// your deploy tool to do it.
package rollback

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
)

// Policy is set per service.
type Policy struct {
	// Mode is "off", "recommend" (default for critical services) or "auto".
	Mode string `yaml:"mode" json:"mode"`
	// MinPriority triggers the policy: a new issue at this priority or higher. Default P0.
	MinPriority string `yaml:"min_priority" json:"min_priority"`
	// HookURL is called in auto mode. It receives the Advice as JSON.
	HookURL string `yaml:"hook_url" json:"hook_url,omitempty"`
}

// Advice is the rollback decision for a deploy.
type Advice struct {
	Recommended bool      `json:"recommended"`
	Executed    bool      `json:"executed"`
	Reason      string    `json:"reason,omitempty"`
	Action      string    `json:"action,omitempty"`
	Target      string    `json:"target_version,omitempty"`
	At          time.Time `json:"at,omitempty"`
	Error       string    `json:"error,omitempty"`
}

// Decide looks at the current issues and returns advice, or nil when no
// rollback is needed. Only issues this deploy introduced count.
func Decide(p Policy, d deploy.Deploy, issues []*triage.Issue, now time.Time) *Advice {
	if p.Mode == "" || p.Mode == "off" {
		return nil
	}
	min := p.MinPriority
	if min == "" {
		min = triage.P0
	}
	for _, is := range issues {
		if is.Status != triage.New || is.Priority == "" || triage.Rank(is.Priority) > triage.Rank(min) {
			continue
		}
		a := &Advice{
			Recommended: true,
			Reason:      fmt.Sprintf("new %s issue: %s", is.Priority, is.Title),
			Target:      d.PreviousVersion,
			At:          now,
		}
		switch d.Strategy {
		case "blue-green", "bluegreen":
			a.Action = fmt.Sprintf("switch traffic back to the previous environment running %s", orUnknown(d.PreviousVersion))
		case "canary":
			a.Action = "stop the canary and send all traffic to the stable version"
		default:
			a.Action = fmt.Sprintf("redeploy %s", orUnknown(d.PreviousVersion))
		}
		return a
	}
	return nil
}

// Execute calls the hook for an auto rollback.
func Execute(ctx context.Context, p Policy, d deploy.Deploy, a *Advice, client *http.Client) error {
	if p.Mode != "auto" || p.HookURL == "" || a == nil || !a.Recommended {
		return nil
	}
	body, _ := json.Marshal(map[string]any{"event": "rollback.requested", "deploy": d, "advice": a})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.HookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("rollback hook: status %d", resp.StatusCode)
	}
	a.Executed = true
	return nil
}

func orUnknown(v string) string {
	if v == "" {
		return "the previous version"
	}
	return v
}
