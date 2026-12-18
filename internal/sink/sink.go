// Package sink opens tickets and sends notifications for issues.
package sink

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/owners"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
)

// Sink receives issues. Open is called once per issue per deploy; Update is
// called when an open issue's priority goes up.
type Sink interface {
	Name() string
	Open(ctx context.Context, d deploy.Deploy, is *triage.Issue) (triage.Ticket, error)
	Update(ctx context.Context, d deploy.Deploy, is *triage.Issue, t triage.Ticket, note string) error
}

// Title is the one-line ticket title.
func Title(d deploy.Deploy, is *triage.Issue) string {
	t := fmt.Sprintf("[%s] %s: %s", is.Priority, d.Service, is.Title)
	if len(t) > 180 {
		t = t[:177] + "..."
	}
	return t
}

// Body renders a Markdown ticket body.
func Body(d deploy.Deploy, is *triage.Issue) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s %s issue** in `%s` after deploy `%s`", is.Priority, is.Status, d.Service, d.Version)
	if d.PreviousVersion != "" {
		fmt.Fprintf(&b, " (previous: `%s`)", d.PreviousVersion)
	}
	b.WriteString("\n\n")
	if is.Summary != "" {
		b.WriteString(is.Summary + "\n\n")
	}
	fmt.Fprintf(&b, "| | |\n|---|---|\n| Occurrences | %d (%.1f per minute) |\n| Users affected | %d |\n| Before the deploy | %d (%.1f per minute) |\n| First seen | %s |\n| Fingerprint | `%s` |\n\n",
		is.Count, is.RatePerMin, is.AffectedUsers, is.BaselineCount, is.BaselineRate, is.FirstSeen.UTC().Format(time.RFC3339), is.ID)
	b.WriteString("**Why this priority**\n")
	for _, r := range is.Reasons {
		b.WriteString("- " + r + "\n")
	}
	if a := is.Assignment; a != nil {
		b.WriteString("\n**Suggested owner**")
		if a.Assignee != "" {
			fmt.Fprintf(&b, ": %s", a.Assignee)
		}
		fmt.Fprintf(&b, " (confidence: %s)\n", a.Confidence)
		for _, r := range a.Reasons {
			b.WriteString("- " + r + "\n")
		}
	}
	b.WriteString("\n**Sample**\n```\n" + is.Sample.Message + "\n")
	if is.Sample.Stack != "" {
		st := is.Sample.Stack
		if len(st) > 3000 {
			st = st[:3000] + "\n..."
		}
		b.WriteString(st + "\n")
	}
	b.WriteString("```\n\n<sub>Opened by deploy-watch</sub>\n")
	return b.String()
}

// Log writes tickets as text. It is the default sink.
type Log struct {
	W  io.Writer
	mu sync.Mutex
	n  int
}

func (l *Log) Name() string { return "log" }

func (l *Log) Open(_ context.Context, d deploy.Deploy, is *triage.Issue) (triage.Ticket, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n++
	id := fmt.Sprintf("LOG-%d", l.n)
	who := ""
	if is.Assignment != nil && is.Assignment.Assignee != "" {
		who = " -> " + is.Assignment.Assignee
	}
	fmt.Fprintf(l.W, "ticket %s opened: %s%s\n", id, Title(d, is), who)
	return triage.Ticket{Sink: "log", ID: id}, nil
}

func (l *Log) Update(_ context.Context, _ deploy.Deploy, _ *triage.Issue, t triage.Ticket, note string) error {
	fmt.Fprintf(l.W, "ticket %s updated: %s\n", t.ID, note)
	return nil
}

// Memory keeps tickets in memory. Tests and the demo use it.
type Memory struct {
	mu      sync.Mutex
	Opened  []string
	Updates []string
}

func (m *Memory) Name() string { return "memory" }

func (m *Memory) Open(_ context.Context, d deploy.Deploy, is *triage.Issue) (triage.Ticket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Opened = append(m.Opened, Title(d, is))
	return triage.Ticket{Sink: "memory", ID: fmt.Sprintf("MEM-%d", len(m.Opened))}, nil
}

func (m *Memory) Update(_ context.Context, _ deploy.Deploy, _ *triage.Issue, t triage.Ticket, note string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Updates = append(m.Updates, t.ID+": "+note)
	return nil
}

func postJSON(ctx context.Context, c *http.Client, url string, headers map[string]string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if c == nil {
		c = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: status %d: %s", url, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func lookup(people owners.Directory, handle string, pick func(owners.Person) string) string {
	if p, ok := people.Find(handle); ok {
		return pick(p)
	}
	return ""
}
