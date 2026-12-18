package summary

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
)

var (
	dep = deploy.Deploy{Service: "orders-api", Version: "v2", PreviousVersion: "v1"}
	iss = &triage.Issue{Status: triage.New, Priority: "P0", Count: 12, RatePerMin: 4, AffectedUsers: 3}
)

func TestTemplate(t *testing.T) {
	s, err := Template{}.Summarize(context.Background(), dep, iss)
	if err != nil || !strings.Contains(s, "orders-api") || !strings.Contains(s, "v2") {
		t.Fatalf("template summary %q %v", s, err)
	}
}

func TestNewClaudeNeedsModel(t *testing.T) {
	if _, err := NewClaude("", "k"); err == nil {
		t.Fatal("want an error without a model id")
	}
}

func fake(t *testing.T, body string, sawFacts *bool) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "Occurrences: 12") {
			*sawFacts = true
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestClaudeUsesModelText(t *testing.T) {
	var saw bool
	url := fake(t, `{"id":"m","type":"message","role":"assistant","model":"test-model","stop_reason":"end_turn",
		"content":[{"type":"text","text":"  The new discount code panics.  "}],"usage":{"input_tokens":1,"output_tokens":1}}`, &saw)
	c, err := NewClaude("test-model", "k", option.WithBaseURL(url), option.WithMaxRetries(0))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := c.Summarize(context.Background(), dep, iss)
	if s != "The new discount code panics." || !saw {
		t.Fatalf("summary %q, facts sent %v", s, saw)
	}
}

func TestClaudeFallsBackOnRefusal(t *testing.T) {
	var saw bool
	url := fake(t, `{"id":"m","type":"message","role":"assistant","model":"test-model","stop_reason":"refusal",
		"content":[],"usage":{"input_tokens":1,"output_tokens":0}}`, &saw)
	c, _ := NewClaude("test-model", "k", option.WithBaseURL(url), option.WithMaxRetries(0))
	s, _ := c.Summarize(context.Background(), dep, iss)
	want, _ := Template{}.Summarize(context.Background(), dep, iss)
	if s != want {
		t.Fatalf("got %q, want template %q", s, want)
	}
}
