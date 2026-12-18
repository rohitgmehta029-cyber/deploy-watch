package sink

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/owners"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
)

// GitHubIssues opens an issue per problem in a repository.
type GitHubIssues struct {
	Repo    string // owner/name
	Token   string
	Labels  []string
	People  owners.Directory
	BaseURL string
	Client  *http.Client
}

func (g *GitHubIssues) Name() string { return "github" }

func (g *GitHubIssues) base() string {
	if g.BaseURL != "" {
		return strings.TrimRight(g.BaseURL, "/")
	}
	return "https://api.github.com"
}

func (g *GitHubIssues) headers() map[string]string {
	return map[string]string{"Authorization": "Bearer " + g.Token, "Accept": "application/vnd.github+json"}
}

func (g *GitHubIssues) Open(ctx context.Context, d deploy.Deploy, is *triage.Issue) (triage.Ticket, error) {
	labels := append([]string{"deploy-watch", is.Priority, string(is.Status)}, g.Labels...)
	in := map[string]any{"title": Title(d, is), "body": Body(d, is), "labels": labels}
	if is.Assignment != nil {
		if login := lookup(g.People, is.Assignment.Assignee, func(p owners.Person) string { return p.GitHub }); login != "" {
			in["assignees"] = []string{login}
		}
	}
	var out struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := postJSON(ctx, g.Client, g.base()+"/repos/"+g.Repo+"/issues", g.headers(), in, &out); err != nil {
		return triage.Ticket{}, err
	}
	return triage.Ticket{Sink: g.Name(), ID: fmt.Sprintf("%d", out.Number), URL: out.HTMLURL}, nil
}

func (g *GitHubIssues) Update(ctx context.Context, _ deploy.Deploy, _ *triage.Issue, t triage.Ticket, note string) error {
	return postJSON(ctx, g.Client, g.base()+"/repos/"+g.Repo+"/issues/"+t.ID+"/comments", g.headers(),
		map[string]string{"body": note}, nil)
}

// Jira opens an issue in a Jira project through the REST API (v2).
type Jira struct {
	BaseURL    string // https://your-site.atlassian.net
	Email      string
	Token      string
	Project    string
	IssueType  string            // default Bug
	Priorities map[string]string // P0 -> Highest, and so on
	People     owners.Directory
	Client     *http.Client
}

func (j *Jira) Name() string { return "jira" }

func (j *Jira) headers() map[string]string {
	auth := base64.StdEncoding.EncodeToString([]byte(j.Email + ":" + j.Token))
	return map[string]string{"Authorization": "Basic " + auth, "Accept": "application/json"}
}

func (j *Jira) Open(ctx context.Context, d deploy.Deploy, is *triage.Issue) (triage.Ticket, error) {
	typ := j.IssueType
	if typ == "" {
		typ = "Bug"
	}
	prios := j.Priorities
	if prios == nil {
		prios = map[string]string{"P0": "Highest", "P1": "High", "P2": "Medium"}
	}
	fields := map[string]any{
		"project":     map[string]string{"key": j.Project},
		"summary":     Title(d, is),
		"description": Body(d, is),
		"issuetype":   map[string]string{"name": typ},
		"labels":      []string{"deploy-watch", "deploy-" + sanitizeLabel(d.Version)},
	}
	if p := prios[is.Priority]; p != "" {
		fields["priority"] = map[string]string{"name": p}
	}
	if is.Assignment != nil {
		if id := lookup(j.People, is.Assignment.Assignee, func(p owners.Person) string { return p.Jira }); id != "" {
			fields["assignee"] = map[string]string{"accountId": id}
		}
	}
	var out struct {
		Key string `json:"key"`
	}
	base := strings.TrimRight(j.BaseURL, "/")
	if err := postJSON(ctx, j.Client, base+"/rest/api/2/issue", j.headers(), map[string]any{"fields": fields}, &out); err != nil {
		return triage.Ticket{}, err
	}
	return triage.Ticket{Sink: j.Name(), ID: out.Key, URL: base + "/browse/" + out.Key}, nil
}

func (j *Jira) Update(ctx context.Context, _ deploy.Deploy, _ *triage.Issue, t triage.Ticket, note string) error {
	return postJSON(ctx, j.Client, strings.TrimRight(j.BaseURL, "/")+"/rest/api/2/issue/"+t.ID+"/comment",
		j.headers(), map[string]string{"body": note}, nil)
}

func sanitizeLabel(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' {
			return '-'
		}
		return r
	}, s)
}

// Slack posts to an incoming webhook.
type Slack struct {
	WebhookURL string
	People     owners.Directory
	Client     *http.Client
}

func (s *Slack) Name() string { return "slack" }

func (s *Slack) mention(handle string) string {
	if id := lookup(s.People, handle, func(p owners.Person) string { return p.Slack }); id != "" {
		return "<@" + id + ">"
	}
	return handle
}

func (s *Slack) Open(ctx context.Context, d deploy.Deploy, is *triage.Issue) (triage.Ticket, error) {
	icon := map[string]string{"P0": ":rotating_light:", "P1": ":warning:", "P2": ":information_source:"}[is.Priority]
	var b strings.Builder
	fmt.Fprintf(&b, "%s *%s* %s issue in `%s` after `%s`\n>%s\n", icon, is.Priority, is.Status, d.Service, d.Version, is.Title)
	fmt.Fprintf(&b, "%d errors (%.1f/min), %d users affected", is.Count, is.RatePerMin, is.AffectedUsers)
	if a := is.Assignment; a != nil && a.Assignee != "" {
		fmt.Fprintf(&b, "\nSuggested owner: %s", s.mention(a.Assignee))
		if a.SuspectFile != "" {
			fmt.Fprintf(&b, " (`%s`)", a.SuspectFile)
		}
		if a.OnCall != "" && a.OnCall != a.Assignee {
			fmt.Fprintf(&b, ", on call: %s", s.mention(a.OnCall))
		}
	}
	for _, t := range is.Tickets {
		if t.URL != "" {
			fmt.Fprintf(&b, "\n<%s|%s ticket %s>", t.URL, t.Sink, t.ID)
		}
	}
	if err := postJSON(ctx, s.Client, s.WebhookURL, nil, map[string]string{"text": b.String()}, nil); err != nil {
		return triage.Ticket{}, err
	}
	return triage.Ticket{Sink: s.Name()}, nil
}

func (s *Slack) Update(ctx context.Context, d deploy.Deploy, is *triage.Issue, _ triage.Ticket, note string) error {
	return postJSON(ctx, s.Client, s.WebhookURL, nil,
		map[string]string{"text": fmt.Sprintf("Update on `%s` %s: %s", d.Service, is.Title, note)}, nil)
}

// Webhook posts the issue as JSON to any URL.
type Webhook struct {
	URL     string
	Headers map[string]string
	Client  *http.Client
}

func (w *Webhook) Name() string { return "webhook" }

func (w *Webhook) Open(ctx context.Context, d deploy.Deploy, is *triage.Issue) (triage.Ticket, error) {
	err := postJSON(ctx, w.Client, w.URL, w.Headers, map[string]any{"event": "issue.opened", "deploy": d, "issue": is}, nil)
	return triage.Ticket{Sink: w.Name()}, err
}

func (w *Webhook) Update(ctx context.Context, d deploy.Deploy, is *triage.Issue, _ triage.Ticket, note string) error {
	return postJSON(ctx, w.Client, w.URL, w.Headers, map[string]any{"event": "issue.updated", "deploy": d, "issue": is, "note": note}, nil)
}
