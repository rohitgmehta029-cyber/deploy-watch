package owners

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/fingerprint"
)

const sampleCodeOwners = `
# default owners
*                       @acme/platform
*.md                    @acme/docs
/internal/pricing/      @acme/pricing
internal/orders/        @acme/checkout @lena
docs                    @acme/docs     # inline comment
**/migrations/*.sql     @acme/data
/internal/notify/email.go @priya
`

func TestCodeOwnersMatching(t *testing.T) {
	co, err := ParseCodeOwners(strings.NewReader(sampleCodeOwners))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"internal/pricing/discount.go":  "@acme/pricing",
		"internal/orders/create.go":     "@acme/checkout",
		"README.md":                     "@acme/docs",
		"cmd/server/main.go":            "@acme/platform",
		"web/docs/intro.txt":            "@acme/docs",
		"db/migrations/0042_add.sql":    "@acme/data",
		"db/migrations/2026/0042.sql":   "@acme/platform",
		"internal/notify/email.go":      "@priya",
		"internal/notify/email_test.go": "@acme/platform",
		"/internal/pricing/rules.go":    "@acme/pricing",
	}
	for path, want := range cases {
		got, _ := co.Owners(path)
		if len(got) == 0 || got[0] != want {
			t.Errorf("Owners(%q) = %v, want %s", path, got, want)
		}
	}
}

func TestDoubleStarMatchesAnyDepth(t *testing.T) {
	co, _ := ParseCodeOwners(strings.NewReader("**/handlers/ @acme/api\n"))
	for _, p := range []string{"handlers/a.go", "svc/handlers/a.go", "a/b/handlers/c/d.go"} {
		if got, _ := co.Owners(p); len(got) != 1 {
			t.Errorf("%s not matched", p)
		}
	}
}

func TestRotation(t *testing.T) {
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC) // a Monday
	s := Schedule{"pricing": {
		Members: []string{"asha", "marco", "dana"},
		Start:   start,
		Overrides: []Override{{Person: "lena",
			Start: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC),
			End:   time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)}},
	}}
	cases := []struct {
		at   time.Time
		want string
	}{
		{start.Add(time.Hour), "asha"},
		{start.Add(8 * 24 * time.Hour), "marco"},
		{start.Add(15 * 24 * time.Hour), "dana"},
		{start.Add(22 * 24 * time.Hour), "asha"},
		{time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC), "lena"},
	}
	for _, c := range cases {
		got, err := s.Who(context.Background(), "pricing", c.at)
		if err != nil || got != c.want {
			t.Errorf("Who(%s) = %q, %v; want %q", c.at, got, err, c.want)
		}
	}
	if _, err := s.Who(context.Background(), "nobody", start); err != ErrNoRotation {
		t.Errorf("want ErrNoRotation, got %v", err)
	}
}

type fakeBlame map[string]string

func (f fakeBlame) Blame(_ context.Context, _, file string, _ int) (string, error) {
	return f[file], nil
}

func newAssigner(t *testing.T) *Assigner {
	co, _ := ParseCodeOwners(strings.NewReader(sampleCodeOwners))
	return &Assigner{
		CodeOwners: co,
		People: Directory{
			{Handle: "asha", Team: "pricing", Emails: []string{"asha@acme.dev"}, GitHub: "asha-k"},
			{Handle: "marco", Team: "pricing"},
			{Handle: "priya", Team: "growth", Emails: []string{"priya@acme.dev"}},
		},
		Blamer:      fakeBlame{"internal/notify/email.go": "priya@acme.dev"},
		OnCall:      Schedule{"pricing": {Members: []string{"marco"}}, "growth": {Members: []string{"tom"}}},
		DefaultTeam: "checkout",
	}
}

func TestAssignChangedFileIsHighConfidence(t *testing.T) {
	a := newAssigner(t)
	sig := fingerprint.Signature{Frames: []fingerprint.Frame{
		{Func: "ApplyDiscount", File: "internal/pricing/discount.go", Line: 57},
		{Func: "Create", File: "internal/orders/create.go", Line: 112},
	}}
	changes := []deploy.Change{{Path: "internal/pricing/discount.go", Author: "asha-k", Commit: "9f1c2ab77"}}
	got := a.Assign(context.Background(), sig, deploy.Deploy{}, changes, time.Now())
	if got.Confidence != "high" || got.SuspectFile != "internal/pricing/discount.go" {
		t.Fatalf("got %+v", got)
	}
	if got.Author != "asha" || got.Team != "pricing" || got.OnCall != "marco" || got.Assignee != "asha" {
		t.Fatalf("got %+v", got)
	}
}

func TestAssignUnchangedFileGoesToOnCall(t *testing.T) {
	a := newAssigner(t)
	sig := fingerprint.Signature{Frames: []fingerprint.Frame{{Func: "Send", File: "internal/notify/email.go", Line: 30}}}
	got := a.Assign(context.Background(), sig, deploy.Deploy{}, nil, time.Now())
	if got.Confidence != "medium" || got.Author != "priya" || got.Team != "growth" || got.Assignee != "tom" {
		t.Fatalf("got %+v", got)
	}
}

func TestAssignNoFramesUsesDefaultTeam(t *testing.T) {
	a := newAssigner(t)
	got := a.Assign(context.Background(), fingerprint.Signature{}, deploy.Deploy{}, nil, time.Now())
	if got.Team != "checkout" || got.Confidence != "low" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseBlameAuthor(t *testing.T) {
	out := []byte("9f1c2ab 30 30 1\nauthor Priya\nauthor-mail <priya@acme.dev>\nauthor-time 1765000000\n")
	if got := ParseBlameAuthor(out); got != "priya@acme.dev" {
		t.Fatalf("got %q", got)
	}
}
