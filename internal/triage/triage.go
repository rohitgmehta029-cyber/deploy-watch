// Package triage groups errors into issues, compares them with the
// pre-deploy baseline and sets a priority.
package triage

import (
	"fmt"
	"sort"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/fingerprint"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/logs"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/owners"
)

// Status says how an issue relates to the deploy.
type Status string

const (
	// New issues never appeared in the baseline window: this deploy caused them.
	New Status = "new"
	// Regressed issues existed before, but got much more frequent after the deploy.
	Regressed Status = "regressed"
	// Existing issues were already there at about the same rate. Not this deploy's fault.
	Existing Status = "existing"
)

// Priority levels. Empty means "not ticketed".
const (
	P0 = "P0"
	P1 = "P1"
	P2 = "P2"
)

// Criticality of a service, set in config.
const (
	Critical = "critical"
	High     = "high"
	Normal   = "normal"
	Low      = "low"
)

// Threshold triggers a priority when either limit is reached.
type Threshold struct {
	RatePerMin float64 `yaml:"rate_per_min" json:"rate_per_min"`
	Users      int     `yaml:"users" json:"users"`
}

// Policy holds the tunable rules.
type Policy struct {
	// MinEvents is how many occurrences an issue needs before it counts (noise filter).
	MinEvents int `yaml:"min_events" json:"min_events"`
	// RegressionFactor: an existing issue counts as regressed when its rate
	// grows by at least this factor...
	RegressionFactor float64 `yaml:"regression_factor" json:"regression_factor"`
	// ...and reaches at least this rate.
	RegressionMinRate float64   `yaml:"regression_min_rate" json:"regression_min_rate"`
	P0                Threshold `yaml:"p0" json:"p0"`
	P1                Threshold `yaml:"p1" json:"p1"`
	// CrashIsP0 makes any new panic or fatal error on a critical service a P0.
	CrashIsP0 bool `yaml:"crash_is_p0" json:"crash_is_p0"`
}

// DefaultPolicy is a sensible starting point.
func DefaultPolicy() Policy {
	return Policy{
		MinEvents:         5,
		RegressionFactor:  3,
		RegressionMinRate: 1,
		P0:                Threshold{RatePerMin: 20, Users: 50},
		P1:                Threshold{RatePerMin: 5, Users: 10},
		CrashIsP0:         true,
	}
}

// Ticket points at the ticket opened for an issue.
type Ticket struct {
	Sink string `json:"sink"`
	ID   string `json:"id,omitempty"`
	URL  string `json:"url,omitempty"`
}

// Issue is one error, grouped by fingerprint.
type Issue struct {
	ID            string                `json:"id"`
	Service       string                `json:"service"`
	Title         string                `json:"title"`
	Status        Status                `json:"status"`
	Priority      string                `json:"priority,omitempty"`
	Reasons       []string              `json:"reasons,omitempty"`
	Level         string                `json:"level"`
	Count         int                   `json:"count"`
	RatePerMin    float64               `json:"rate_per_min"`
	BaselineCount int                   `json:"baseline_count"`
	BaselineRate  float64               `json:"baseline_rate_per_min"`
	AffectedUsers int                   `json:"affected_users"`
	FirstSeen     time.Time             `json:"first_seen"`
	LastSeen      time.Time             `json:"last_seen"`
	Sample        logs.Entry            `json:"sample"`
	Signature     fingerprint.Signature `json:"signature"`
	Assignment    *owners.Assignment    `json:"assignment,omitempty"`
	Summary       string                `json:"summary,omitempty"`
	Tickets       []Ticket              `json:"tickets,omitempty"`

	users map[string]struct{}
}

// Tracker holds the baseline and the issues seen since the deploy.
type Tracker struct {
	Service     string
	Criticality string
	DeployAt    time.Time
	Policy      Policy
	FPOptions   fingerprint.Options

	baseline       map[string]*Issue
	baselineWindow time.Duration
	issues         map[string]*Issue
}

// NewTracker returns an empty tracker.
func NewTracker(service, criticality string, deployAt time.Time, p Policy, fp fingerprint.Options) *Tracker {
	if criticality == "" {
		criticality = Normal
	}
	return &Tracker{Service: service, Criticality: criticality, DeployAt: deployAt, Policy: p, FPOptions: fp,
		baseline: map[string]*Issue{}, issues: map[string]*Issue{}}
}

// SetBaseline records what was failing before the deploy.
func (t *Tracker) SetBaseline(entries []logs.Entry, window time.Duration) {
	t.baselineWindow = window
	for _, e := range entries {
		t.add(t.baseline, e)
	}
}

// Add records entries seen after the deploy.
func (t *Tracker) Add(entries []logs.Entry) {
	for _, e := range entries {
		if e.Time.Before(t.DeployAt) {
			continue
		}
		t.add(t.issues, e)
	}
}

func (t *Tracker) add(into map[string]*Issue, e logs.Entry) {
	sig := fingerprint.Compute(e.Message, e.Stack, t.FPOptions)
	is, ok := into[sig.ID]
	if !ok {
		is = &Issue{ID: sig.ID, Service: t.Service, Title: sig.Title, Signature: sig, Sample: e,
			FirstSeen: e.Time, Level: e.Level, users: map[string]struct{}{}}
		into[sig.ID] = is
	}
	is.Count++
	if e.Time.After(is.LastSeen) {
		is.LastSeen = e.Time
	}
	if e.Time.Before(is.FirstSeen) {
		is.FirstSeen = e.Time
	}
	if severity(e.Level) > severity(is.Level) {
		is.Level = e.Level
	}
	if e.UserID != "" {
		is.users[e.UserID] = struct{}{}
		is.AffectedUsers = len(is.users)
	}
}

// Evaluate classifies and prioritises every issue as of now. Issues below the
// noise floor are left out. Results are sorted by priority, then count.
func (t *Tracker) Evaluate(now time.Time) []*Issue {
	elapsed := now.Sub(t.DeployAt).Minutes()
	if elapsed < 1 {
		elapsed = 1
	}
	baseMin := t.baselineWindow.Minutes()
	if baseMin < 1 {
		baseMin = 1
	}
	var out []*Issue
	for id, is := range t.issues {
		if is.Count < t.Policy.MinEvents {
			continue
		}
		is.RatePerMin = round(float64(is.Count) / elapsed)
		is.Reasons = nil
		if b, ok := t.baseline[id]; ok {
			is.BaselineCount = b.Count
			is.BaselineRate = round(float64(b.Count) / baseMin)
			if is.RatePerMin >= is.BaselineRate*t.Policy.RegressionFactor && is.RatePerMin >= t.Policy.RegressionMinRate {
				is.Status = Regressed
				is.Reasons = append(is.Reasons, fmt.Sprintf("rate went from %.1f to %.1f per minute after the deploy", is.BaselineRate, is.RatePerMin))
			} else {
				is.Status = Existing
				is.Reasons = append(is.Reasons, fmt.Sprintf("already happening before the deploy (%d times in the baseline window)", b.Count))
			}
		} else {
			is.Status = New
			is.Reasons = append(is.Reasons, "first seen after this deploy")
		}
		is.Priority = t.priority(is)
		out = append(out, is)
	}
	sort.Slice(out, func(i, j int) bool {
		pi, pj := prioRank(out[i].Priority), prioRank(out[j].Priority)
		if pi != pj {
			return pi < pj
		}
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (t *Tracker) priority(is *Issue) string {
	if is.Status == Existing {
		return ""
	}
	p := t.Policy
	crit := t.Criticality == Critical
	critOrHigh := crit || t.Criticality == High
	crash := severity(is.Level) >= 3
	var prio string
	switch {
	case crash && crit && p.CrashIsP0 && is.Status == New:
		prio = P0
		is.Reasons = append(is.Reasons, fmt.Sprintf("%s on a critical service", is.Level))
	case hits(is, p.P0) && critOrHigh:
		prio = P0
		is.Reasons = append(is.Reasons, t.volumeReason(is, p.P0), fmt.Sprintf("service is %s", t.Criticality))
	case hits(is, p.P0) || hits(is, p.P1):
		prio = P1
		th := p.P1
		if hits(is, p.P0) {
			th = p.P0
		}
		is.Reasons = append(is.Reasons, t.volumeReason(is, th))
	default:
		prio = P2
		is.Reasons = append(is.Reasons, fmt.Sprintf("low volume so far (%.1f per minute, %d users)", is.RatePerMin, is.AffectedUsers))
	}
	if t.Criticality == Low && prio != P2 {
		prio = P2
		is.Reasons = append(is.Reasons, "capped at P2 because the service is low criticality")
	}
	if is.Status == Regressed && prio == P0 {
		prio = P1
		is.Reasons = append(is.Reasons, "regressions are capped at P1 since the error predates the deploy")
	}
	return prio
}

func (t *Tracker) volumeReason(is *Issue, th Threshold) string {
	if th.RatePerMin > 0 && is.RatePerMin >= th.RatePerMin {
		return fmt.Sprintf("%.1f errors per minute (limit %.0f)", is.RatePerMin, th.RatePerMin)
	}
	return fmt.Sprintf("%d users affected (limit %d)", is.AffectedUsers, th.Users)
}

func hits(is *Issue, th Threshold) bool {
	return (th.RatePerMin > 0 && is.RatePerMin >= th.RatePerMin) || (th.Users > 0 && is.AffectedUsers >= th.Users)
}

func severity(level string) int {
	switch level {
	case "panic", "fatal", "emergency", "alert":
		return 3
	case "critical", "crit":
		return 2
	case "error", "err":
		return 1
	}
	return 0
}

func prioRank(p string) int {
	switch p {
	case P0:
		return 0
	case P1:
		return 1
	case P2:
		return 2
	}
	return 3
}

// Rank orders priorities: lower is more urgent. Unknown or empty ranks last.
func Rank(p string) int { return prioRank(p) }

func round(f float64) float64 { return float64(int(f*10+0.5)) / 10 }
