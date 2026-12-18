// Package watcher runs the post-deploy watch: baseline, poll, triage, assign,
// ticket and (optionally) roll back.
package watcher

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/fingerprint"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/logs"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/owners"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/rollback"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/sink"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/summary"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
)

// Clock lets tests and the demo fast-forward time.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// RealClock is wall-clock time.
type RealClock struct{}

func (RealClock) Now() time.Time                         { return time.Now().UTC() }
func (RealClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// FakeClock jumps forward instead of sleeping.
type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func NewFakeClock(t time.Time) *FakeClock { return &FakeClock{now: t} }

func (f *FakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *FakeClock) After(d time.Duration) <-chan time.Time {
	f.mu.Lock()
	f.now = f.now.Add(d)
	t := f.now
	f.mu.Unlock()
	ch := make(chan time.Time, 1)
	ch <- t
	return ch
}

// Service is the per-service config the watcher needs.
type Service struct {
	Name        string
	Criticality string
	Team        string
	Rollback    rollback.Policy
}

// Watcher wires everything together. One Watcher can watch many deploys.
type Watcher struct {
	Source     logs.Source
	Changes    deploy.ChangeSource
	Assigner   *owners.Assigner
	Sinks      []sink.Sink
	Summarizer summary.Summarizer
	Policy     triage.Policy
	FP         fingerprint.Options
	Clock      Clock
	Log        *slog.Logger
	HTTP       *http.Client

	Baseline time.Duration // window before the deploy to compare with (default 1h)
	Window   time.Duration // how long to watch after the deploy (default 30m)
	Interval time.Duration // poll interval (default 1m)
	// SettleDelay is how long to wait after the deploy before the first
	// check, so start-up noise during the switch-over doesn't count. Default 0.
	SettleDelay time.Duration

	Services map[string]Service
}

// Verdict summarises a watch.
type Verdict string

const (
	Watching            Verdict = "watching"
	Healthy             Verdict = "healthy"
	Degraded            Verdict = "degraded"
	RollbackRecommended Verdict = "rollback_recommended"
	RolledBack          Verdict = "rolled_back"
)

// Event is one line of the watch timeline.
type Event struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Report is the state of a watch. It is updated as the watch runs.
type Report struct {
	Deploy   deploy.Deploy    `json:"deploy"`
	Verdict  Verdict          `json:"verdict"`
	Started  time.Time        `json:"started"`
	Finished time.Time        `json:"finished,omitempty"`
	Issues   []*triage.Issue  `json:"issues"`
	Rollback *rollback.Advice `json:"rollback,omitempty"`
	Timeline []Event          `json:"timeline"`
	Errors   []string         `json:"errors,omitempty"`
}

func (r *Report) note(at time.Time, format string, args ...any) {
	r.Timeline = append(r.Timeline, Event{At: at, Text: fmt.Sprintf(format, args...)})
}

func (w *Watcher) defaults() {
	if w.Clock == nil {
		w.Clock = RealClock{}
	}
	if w.Log == nil {
		w.Log = slog.Default()
	}
	if w.Baseline <= 0 {
		w.Baseline = time.Hour
	}
	if w.Window <= 0 {
		w.Window = 30 * time.Minute
	}
	if w.Interval <= 0 {
		w.Interval = time.Minute
	}
	if w.Summarizer == nil {
		w.Summarizer = summary.Template{}
	}
	if w.Policy.MinEvents == 0 {
		w.Policy = triage.DefaultPolicy()
	}
}

// Run watches one deploy until the window closes or ctx is cancelled.
// onUpdate, if set, gets a copy of the report after every poll.
func (w *Watcher) Run(ctx context.Context, d deploy.Deploy, onUpdate func(Report)) (*Report, error) {
	w.defaults()
	if err := d.Validate(); err != nil {
		return nil, err
	}
	svc := w.Services[d.Service]
	if svc.Name == "" {
		svc = Service{Name: d.Service, Criticality: triage.Normal}
	}
	rep := &Report{Deploy: d, Verdict: Watching, Started: w.Clock.Now(), Issues: []*triage.Issue{}, Timeline: []Event{}}
	emit := func() {
		if onUpdate != nil {
			onUpdate(snapshot(rep))
		}
	}
	rep.note(d.At, "deploy %s of %s (%s, %s); watching for %s", d.Version, d.Service, orDash(d.Strategy), svc.Criticality, w.Window)

	changes, err := deploy.Changed(ctx, d, w.Changes)
	if err != nil {
		rep.Errors = append(rep.Errors, "changes: "+err.Error())
		w.Log.Warn("could not list changed files", "deploy", d.ID, "err", err)
	}
	rep.Deploy.Changes = changes

	base, err := w.Source.Query(ctx, d.Service, d.At.Add(-w.Baseline), d.At)
	if err != nil {
		return nil, fmt.Errorf("baseline query: %w", err)
	}
	tr := triage.NewTracker(d.Service, svc.Criticality, d.At, w.Policy, w.FP)
	tr.SetBaseline(base, w.Baseline)
	rep.note(d.At, "baseline: %d errors in the %s before the deploy", len(base), w.Baseline)
	emit()

	assigner := w.assignerFor(svc)
	opened := map[string]string{} // issue id -> priority when last handled
	end := d.At.Add(w.Window)
	from := d.At
	if w.SettleDelay > 0 {
		from = d.At.Add(w.SettleDelay)
	}
	for {
		now := w.Clock.Now()
		if now.After(end) {
			now = end
		}
		if now.After(from) {
			entries, err := w.Source.Query(ctx, d.Service, from, now)
			if err != nil {
				rep.Errors = append(rep.Errors, err.Error())
				w.Log.Warn("log query failed", "deploy", d.ID, "err", err)
			} else {
				tr.Add(entries)
				from = now
			}
			if is := tr.Evaluate(now); is != nil {
				rep.Issues = is
			}
			w.handleIssues(ctx, rep, d, changes, assigner, opened, now)
			w.checkRollback(ctx, rep, svc.Rollback, d, now)
			emit()
		}
		if !now.Before(end) {
			break
		}
		select {
		case <-ctx.Done():
			rep.note(w.Clock.Now(), "watch stopped early")
			rep.Finished = w.Clock.Now()
			rep.Verdict = verdict(rep)
			return rep, ctx.Err()
		case <-w.Clock.After(w.Interval):
		}
	}
	rep.Finished = end
	rep.Verdict = verdict(rep)
	rep.note(end, "watch finished: %s", rep.Verdict)
	emit()
	return rep, nil
}

func (w *Watcher) assignerFor(svc Service) *owners.Assigner {
	if w.Assigner == nil {
		return &owners.Assigner{DefaultTeam: svc.Team}
	}
	a := *w.Assigner
	if svc.Team != "" {
		a.DefaultTeam = svc.Team
	}
	return &a
}

func (w *Watcher) handleIssues(ctx context.Context, rep *Report, d deploy.Deploy, changes []deploy.Change, a *owners.Assigner, opened map[string]string, now time.Time) {
	for _, is := range rep.Issues {
		if is.Priority == "" {
			continue // existing issues are reported, not ticketed
		}
		prevPrio, seen := opened[is.ID]
		if !seen {
			as := a.Assign(ctx, is.Signature, d, changes, now)
			is.Assignment = &as
			if s, err := w.Summarizer.Summarize(ctx, d, is); err == nil {
				is.Summary = s
			}
			for _, s := range w.Sinks {
				t, err := s.Open(ctx, d, is)
				if err != nil {
					rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %v", s.Name(), err))
					continue
				}
				is.Tickets = append(is.Tickets, t)
			}
			opened[is.ID] = is.Priority
			who := ""
			if as.Assignee != "" {
				who = ", suggested owner " + as.Assignee
			}
			rep.note(now, "%s %s: %s (%d errors, %d users%s)", is.Priority, is.Status, is.Title, is.Count, is.AffectedUsers, who)
			continue
		}
		// The tracker keeps the same *Issue across polls, so the assignment,
		// summary and tickets from the first sighting are still on it.
		if triage.Rank(is.Priority) < triage.Rank(prevPrio) {
			note := fmt.Sprintf("priority raised from %s to %s: %d errors, %.1f per minute, %d users", prevPrio, is.Priority, is.Count, is.RatePerMin, is.AffectedUsers)
			for _, t := range is.Tickets {
				for _, s := range w.Sinks {
					if s.Name() == t.Sink {
						if err := s.Update(ctx, d, is, t, note); err != nil {
							rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %v", s.Name(), err))
						}
					}
				}
			}
			rep.note(now, "%s: %s", is.Title, note)
		}
		if triage.Rank(is.Priority) < triage.Rank(prevPrio) {
			opened[is.ID] = is.Priority
		}
	}
}

func (w *Watcher) checkRollback(ctx context.Context, rep *Report, p rollback.Policy, d deploy.Deploy, now time.Time) {
	if rep.Rollback != nil {
		return
	}
	adv := rollback.Decide(p, d, rep.Issues, now)
	if adv == nil {
		return
	}
	rep.Rollback = adv
	rep.note(now, "rollback recommended: %s (%s)", adv.Action, adv.Reason)
	if err := rollback.Execute(ctx, p, d, adv, w.HTTP); err != nil {
		adv.Error = err.Error()
		rep.note(now, "rollback hook failed: %v", err)
	} else if adv.Executed {
		rep.note(now, "rollback hook called")
	}
}

func verdict(r *Report) Verdict {
	if r.Rollback != nil {
		if r.Rollback.Executed {
			return RolledBack
		}
		return RollbackRecommended
	}
	for _, is := range r.Issues {
		if is.Priority != "" {
			return Degraded
		}
	}
	return Healthy
}

func snapshot(r *Report) Report {
	c := *r
	c.Issues = make([]*triage.Issue, len(r.Issues))
	for i, is := range r.Issues {
		cp := *is
		c.Issues[i] = &cp
	}
	c.Timeline = append([]Event(nil), r.Timeline...)
	c.Errors = append([]string(nil), r.Errors...)
	if r.Rollback != nil {
		rb := *r.Rollback
		c.Rollback = &rb
	}
	return c
}

func orDash(s string) string {
	if s == "" {
		return "rolling"
	}
	return s
}
