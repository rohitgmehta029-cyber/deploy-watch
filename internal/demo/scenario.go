// Package demo holds a made-up but realistic deploy, used by `deploywatch
// simulate`, the demo API and the end-to-end tests. Nothing here touches the
// network.
package demo

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/logs"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/owners"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/rollback"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/sink"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/watcher"
)

// CodeOwners is the demo repo's CODEOWNERS file.
const CodeOwners = `*                      @acme/platform
/internal/pricing/     @acme/pricing
/internal/store/       @acme/checkout
/internal/api/         @acme/checkout
/internal/inventory/   @acme/fulfilment
/internal/notify/      @acme/growth
`

// People is the demo team directory.
var People = owners.Directory{
	{Handle: "asha", Name: "Asha", Team: "pricing", GitHub: "asha-k", Emails: []string{"asha@acme.dev"}},
	{Handle: "marco", Name: "Marco", Team: "checkout", Emails: []string{"marco@acme.dev"}},
	{Handle: "lena", Name: "Lena", Team: "checkout", Emails: []string{"lena@acme.dev"}},
	{Handle: "priya", Name: "Priya", Team: "growth", Emails: []string{"priya@acme.dev"}},
	{Handle: "tom", Name: "Tom", Team: "growth"},
	{Handle: "sam", Name: "Sam", Team: "pricing"},
	{Handle: "noor", Name: "Noor", Team: "checkout"},
}

// OnCall is the demo rotation.
var OnCall = owners.Schedule{
	"pricing":    {Members: []string{"sam", "asha"}, Start: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)},
	"checkout":   {Members: []string{"noor", "marco", "lena"}, Start: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)},
	"growth":     {Members: []string{"tom", "priya"}, Start: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)},
	"fulfilment": {Members: []string{"ines"}, Start: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)},
}

type blame map[string]string

func (b blame) Blame(_ context.Context, _, file string, _ int) (string, error) { return b[file], nil }

// Deploy returns the demo deploy at the given time.
func Deploy(at time.Time) deploy.Deploy {
	return deploy.Deploy{
		ID: "orders-api@v2.14.0", Service: "orders-api", Environment: "production",
		Version: "v2.14.0", PreviousVersion: "v2.13.4", Strategy: "blue-green", At: at,
		Commit: "3f9a2c1", PreviousCommit: "b81d77e", Repo: "acme/shop",
		Changes: []deploy.Change{
			{Path: "internal/pricing/discount.go", Author: "asha-k", Commit: "7c41d09"},
			{Path: "internal/store/orders.go", Author: "marco@acme.dev", Commit: "e2b9f13"},
			{Path: "internal/api/handlers.go", Author: "lena@acme.dev", Commit: "1a5e8c0"},
			{Path: "internal/api/routes.go", Author: "lena@acme.dev", Commit: "1a5e8c0"},
		},
	}
}

func goStack(frames ...string) string {
	var b strings.Builder
	b.WriteString("goroutine 87 [running]:\n")
	for i := 0; i+1 < len(frames); i += 2 {
		fmt.Fprintf(&b, "github.com/acme/shop/%s(0xc000%x)\n\t/app/%s +0x%x\n", frames[i], 0x1a0+i, frames[i+1], 0x40+i)
	}
	b.WriteString("net/http.HandlerFunc.ServeHTTP(0x0?, {0x0?, 0x0?}, 0x0?)\n\t/usr/local/go/src/net/http/server.go:2220 +0x29\n")
	return b.String()
}

var (
	stackPanic = goStack(
		"internal/pricing.(*Engine).ApplyDiscount", "internal/pricing/discount.go:88",
		"internal/api.(*Handlers).CreateOrder", "internal/api/handlers.go:141")
	stackDeadlock = goStack(
		"internal/store.(*Orders).Reserve", "internal/store/orders.go:203",
		"internal/api.(*Handlers).CreateOrder", "internal/api/handlers.go:150")
	stackTimeout = goStack(
		"internal/inventory.(*Client).Stock", "internal/inventory/client.go:64",
		"internal/api.(*Handlers).GetProduct", "internal/api/handlers.go:77")
	stackEmail = goStack(
		"internal/notify.(*Mailer).Render", "internal/notify/email.go:52",
		"internal/notify.(*Mailer).OrderShipped", "internal/notify/email.go:31")
	stackSlot = goStack(
		"internal/api.validateSlot", "internal/api/handlers.go:212",
		"internal/api.(*Handlers).CreateOrder", "internal/api/handlers.go:133")
)

// Logs returns the demo's log lines from an hour before the deploy to 30
// minutes after it.
func Logs(at time.Time) []logs.Entry {
	var out []logs.Entry
	add := func(off time.Duration, level, msg, stack string, user int) {
		u := ""
		if user >= 0 {
			u = fmt.Sprintf("u-%04d", user)
		}
		out = append(out, logs.Entry{Time: at.Add(off), Service: "orders-api", Level: level, Message: msg, Stack: stack, UserID: u})
	}
	// Before the deploy: an inventory timeout about once a minute and a rare deadlock.
	for i := -60; i < 30; i++ {
		add(time.Duration(i)*time.Minute+17*time.Second, "error",
			fmt.Sprintf("inventory: timeout after %dms calling 10.4.%d.12:8080", 2000+i%7*100, 1+i%3), stackTimeout, -1)
	}
	for i := 0; i < 6; i++ {
		add(time.Duration(-55+i*9)*time.Minute, "error",
			fmt.Sprintf("store: deadlock detected reserving order %d", 88100+i), stackDeadlock, 400+i)
	}
	// After: a crash in the discount code from minute 2, about 25 a minute.
	for s := 120; s < 30*60; s += 2 + s%3 {
		add(time.Duration(s)*time.Second, "panic",
			"runtime error: invalid memory address or nil pointer dereference", stackPanic, (s*7)%230)
	}
	// The old deadlock gets much more frequent.
	for s := 5; s < 30*60; s += 10 {
		add(time.Duration(s)*time.Second, "error",
			fmt.Sprintf("store: deadlock detected reserving order %d", 90000+s), stackDeadlock, 500+(s/10)%8)
	}
	// A new validation error that starts small and ramps up.
	for s := 180; s < 30*60; {
		add(time.Duration(s)*time.Second, "error",
			fmt.Sprintf("api: invalid delivery_slot %q for zone %d", "2026-12-18T19:00", 4+s%5), stackSlot, 700+(s/7)%30)
		if s < 12*60 {
			s += 50
		} else {
			s += 8
		}
	}
	// A low-volume template error in code this deploy did not touch.
	for s := 8 * 60; s < 30*60; s += 140 {
		add(time.Duration(s)*time.Second, "error",
			`notify: template "order_shipped" missing field "tracking_url"`, stackEmail, 900+(s/140)%4)
	}
	return out
}

// Watcher returns a watcher wired to the demo data, a fake clock and an in-memory sink.
func Watcher(at time.Time, w io.Writer) (*watcher.Watcher, *sink.Memory) {
	co, _ := owners.ParseCodeOwners(strings.NewReader(CodeOwners))
	mem := &sink.Memory{}
	sinks := []sink.Sink{mem}
	if w != nil {
		sinks = append(sinks, &sink.Log{W: w})
	}
	return &watcher.Watcher{
		Source: &logs.Static{Entries: Logs(at)},
		Assigner: &owners.Assigner{
			CodeOwners: co,
			People:     People,
			OnCall:     OnCall,
			Blamer:     blame{"internal/notify/email.go": "priya@acme.dev", "internal/inventory/client.go": "ines@acme.dev"},
		},
		Sinks:    sinks,
		Policy:   triage.DefaultPolicy(),
		Clock:    watcher.NewFakeClock(at.Add(time.Minute)),
		Baseline: time.Hour,
		Window:   30 * time.Minute,
		Interval: time.Minute,
		Services: map[string]watcher.Service{
			"orders-api": {Name: "orders-api", Criticality: triage.Critical, Team: "checkout",
				Rollback: rollback.Policy{Mode: "recommend", MinPriority: triage.P0}},
		},
	}, mem
}

// DefaultTime is the demo's deploy time.
var DefaultTime = time.Date(2026, 12, 18, 14, 30, 0, 0, time.UTC)
