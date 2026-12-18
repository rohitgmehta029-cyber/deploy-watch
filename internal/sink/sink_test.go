package sink

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/owners"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
)

type recorder struct {
	mu   sync.Mutex
	reqs []*http.Request
	body []map[string]any
	resp string
	code int
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, _ := io.ReadAll(req.Body)
	var m map[string]any
	json.Unmarshal(b, &m)
	r.reqs = append(r.reqs, req)
	r.body = append(r.body, m)
	if r.code != 0 {
		w.WriteHeader(r.code)
	}
	w.Write([]byte(r.resp))
}

var (
	people = owners.Directory{{Handle: "asha", GitHub: "asha-k", Slack: "U123", Jira: "acc-9"}}
	dep    = deploy.Deploy{Service: "orders-api", Version: "v2", PreviousVersion: "v1"}
)

func issue() *triage.Issue {
	return &triage.Issue{ID: "abc", Title: "nil pointer in ApplyDiscount", Priority: "P0", Status: triage.New,
		Count: 40, RatePerMin: 20, AffectedUsers: 30, Reasons: []string{"first seen after this deploy"},
		Assignment: &owners.Assignment{Assignee: "asha", Team: "pricing", Confidence: "high", SuspectFile: "internal/pricing/discount.go"}}
}

func TestGitHubIssues(t *testing.T) {
	rec := &recorder{resp: `{"number":17,"html_url":"https://github.test/acme/shop/issues/17"}`, code: 201}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	g := &GitHubIssues{Repo: "acme/shop", Token: "t", BaseURL: srv.URL, People: people}
	tk, err := g.Open(context.Background(), dep, issue())
	if err != nil || tk.ID != "17" || tk.URL == "" {
		t.Fatalf("open: %+v %v", tk, err)
	}
	if rec.reqs[0].URL.Path != "/repos/acme/shop/issues" || rec.reqs[0].Header.Get("Authorization") != "Bearer t" {
		t.Fatalf("request %s %v", rec.reqs[0].URL.Path, rec.reqs[0].Header)
	}
	if a := rec.body[0]["assignees"].([]any); a[0] != "asha-k" {
		t.Fatalf("assignees %v", a)
	}
	if !strings.Contains(rec.body[0]["body"].(string), "Suggested owner") {
		t.Fatal("body lacks owner section")
	}
	if err := g.Update(context.Background(), dep, issue(), tk, "raised"); err != nil {
		t.Fatal(err)
	}
	if rec.reqs[1].URL.Path != "/repos/acme/shop/issues/17/comments" {
		t.Fatalf("comment path %s", rec.reqs[1].URL.Path)
	}
}

func TestJira(t *testing.T) {
	rec := &recorder{resp: `{"key":"OPS-42"}`, code: 201}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	j := &Jira{BaseURL: srv.URL, Email: "a@b.c", Token: "t", Project: "OPS", People: people}
	tk, err := j.Open(context.Background(), dep, issue())
	if err != nil || tk.ID != "OPS-42" || !strings.HasSuffix(tk.URL, "/browse/OPS-42") {
		t.Fatalf("open: %+v %v", tk, err)
	}
	f := rec.body[0]["fields"].(map[string]any)
	if f["priority"].(map[string]any)["name"] != "Highest" || f["assignee"].(map[string]any)["accountId"] != "acc-9" {
		t.Fatalf("fields %v", f)
	}
	if !strings.HasPrefix(rec.reqs[0].Header.Get("Authorization"), "Basic ") {
		t.Fatal("no basic auth")
	}
}

func TestSlackMentionsOwner(t *testing.T) {
	rec := &recorder{resp: "ok"}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	s := &Slack{WebhookURL: srv.URL, People: people}
	if _, err := s.Open(context.Background(), dep, issue()); err != nil {
		t.Fatal(err)
	}
	text := rec.body[0]["text"].(string)
	if !strings.Contains(text, "<@U123>") || !strings.Contains(text, "P0") {
		t.Fatalf("text %q", text)
	}
}

func TestWebhookAndErrors(t *testing.T) {
	rec := &recorder{code: 500, resp: "boom"}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	w := &Webhook{URL: srv.URL, Headers: map[string]string{"X-Key": "k"}}
	_, err := w.Open(context.Background(), dep, issue())
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("want 500 error, got %v", err)
	}
	if rec.reqs[0].Header.Get("X-Key") != "k" || rec.body[0]["event"] != "issue.opened" {
		t.Fatalf("webhook request %v %v", rec.reqs[0].Header, rec.body[0])
	}
}

func TestTitleIsBounded(t *testing.T) {
	is := issue()
	is.Title = strings.Repeat("x", 500)
	if n := len(Title(dep, is)); n > 180 {
		t.Fatalf("title length %d", n)
	}
}
