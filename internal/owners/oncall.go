package owners

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OnCall says who is on call for a team at a given time.
type OnCall interface {
	Who(ctx context.Context, team string, at time.Time) (string, error)
}

// Rotation is a simple in-config rotation: members take turns every Every.
type Rotation struct {
	Members []string      `yaml:"members" json:"members"`
	Start   time.Time     `yaml:"start" json:"start"` // when Members[0]'s first shift began
	Every   time.Duration `yaml:"every" json:"every"` // default one week
	// Overrides replace the rotation for a time range (holidays, swaps).
	Overrides []Override `yaml:"overrides" json:"overrides"`
}

// Override puts Person on call between Start and End.
type Override struct {
	Person string    `yaml:"person" json:"person"`
	Start  time.Time `yaml:"start" json:"start"`
	End    time.Time `yaml:"end" json:"end"`
}

// Schedule maps team names to rotations.
type Schedule map[string]Rotation

// ErrNoRotation means the team has no on-call rotation configured.
var ErrNoRotation = errors.New("no on-call rotation for team")

func (s Schedule) Who(_ context.Context, team string, at time.Time) (string, error) {
	r, ok := s[team]
	if !ok || len(r.Members) == 0 {
		return "", ErrNoRotation
	}
	for _, o := range r.Overrides {
		if !at.Before(o.Start) && at.Before(o.End) {
			return o.Person, nil
		}
	}
	every := r.Every
	if every <= 0 {
		every = 7 * 24 * time.Hour
	}
	elapsed := at.Sub(r.Start)
	if elapsed < 0 {
		elapsed = 0
	}
	idx := int(elapsed/every) % len(r.Members)
	return r.Members[idx], nil
}

// PagerDuty asks PagerDuty who is on call for an escalation policy.
type PagerDuty struct {
	Token string
	// Policies maps team names to escalation policy ids.
	Policies map[string]string
	BaseURL  string
	Client   *http.Client
}

func (p *PagerDuty) Who(ctx context.Context, team string, at time.Time) (string, error) {
	policy, ok := p.Policies[team]
	if !ok {
		return "", ErrNoRotation
	}
	base := p.BaseURL
	if base == "" {
		base = "https://api.pagerduty.com"
	}
	q := url.Values{}
	q.Set("escalation_policy_ids[]", policy)
	q.Set("earliest", "true")
	q.Set("since", at.UTC().Format(time.RFC3339))
	q.Set("until", at.Add(time.Minute).UTC().Format(time.RFC3339))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/oncalls?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Token token="+p.Token)
	req.Header.Set("Accept", "application/json")
	c := p.Client
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("pagerduty: status %d", resp.StatusCode)
	}
	var body struct {
		OnCalls []struct {
			EscalationLevel int `json:"escalation_level"`
			User            struct {
				Summary string `json:"summary"`
			} `json:"user"`
		} `json:"oncalls"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	best := -1
	for i, oc := range body.OnCalls {
		if best < 0 || oc.EscalationLevel < body.OnCalls[best].EscalationLevel {
			best = i
		}
	}
	if best < 0 {
		return "", ErrNoRotation
	}
	return body.OnCalls[best].User.Summary, nil
}
