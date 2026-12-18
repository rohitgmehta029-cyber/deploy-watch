package config

import (
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

func TestExampleConfigLoads(t *testing.T) {
	t.Setenv("LOKI_URL", "http://loki:3100")
	t.Setenv("GITHUB_TOKEN", "ghp_test")
	t.Setenv("SLACK_WEBHOOK_URL", "https://hooks.slack.test/x")
	c, err := Load("../../deploy-watch.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if c.Watch.Window != 30*time.Minute || c.Policy.P0.RatePerMin != 20 {
		t.Fatalf("parsed %+v", c.Watch)
	}
	if c.OnCall.Schedule["pricing"].Every != 168*time.Hour {
		t.Fatalf("rotation %+v", c.OnCall.Schedule["pricing"])
	}
	// The example points at a CODEOWNERS file that won't exist here.
	c.Ownership.CodeOwners = ""
	w, err := c.Build(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Sinks) != 2 || w.Services["orders-api"].Rollback.Mode != "recommend" {
		t.Fatalf("built %+v", w)
	}
}

func TestValidationErrors(t *testing.T) {
	os.Unsetenv("NOPE")
	_, err := Parse(strings.NewReader(`
log_source: {type: loki, loki: {url: "${NOPE}"}}
services:
  - {name: a, criticality: urgent}
  - {name: b, rollback: {mode: auto}}
sinks:
  - {type: github, repo: acme/shop}
  - {type: pager}
summary: {provider: claude}
`))
	if err == nil {
		t.Fatal("want errors")
	}
	for _, want := range []string{"loki.url is required", "criticality \"urgent\"", "needs hook_url", "missing token", "\"pager\" is not supported", "summary.model is required"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}

func TestUnknownFieldRejected(t *testing.T) {
	_, err := Parse(strings.NewReader("log_source: {type: file, file: {path: x}}\nwatch: {windoww: 5m}\n"))
	if err == nil || !strings.Contains(err.Error(), "windoww") {
		t.Fatalf("got %v", err)
	}
}
