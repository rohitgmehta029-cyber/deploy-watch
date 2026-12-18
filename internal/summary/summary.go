// Package summary writes the short plain-language summary at the top of a ticket.
package summary

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
)

// Summarizer writes a few sentences about an issue.
type Summarizer interface {
	Summarize(ctx context.Context, d deploy.Deploy, is *triage.Issue) (string, error)
}

// Template is the default: a deterministic summary built from the facts.
type Template struct{}

func (Template) Summarize(_ context.Context, d deploy.Deploy, is *triage.Issue) (string, error) {
	var b strings.Builder
	switch is.Status {
	case triage.New:
		fmt.Fprintf(&b, "This error started with %s %s: %d occurrences so far, %d users affected.", d.Service, d.Version, is.Count, is.AffectedUsers)
	case triage.Regressed:
		fmt.Fprintf(&b, "This error existed before %s, but it now happens %.1f times per minute instead of %.1f.", d.Version, is.RatePerMin, is.BaselineRate)
	default:
		fmt.Fprintf(&b, "This error was already happening before %s.", d.Version)
	}
	if a := is.Assignment; a != nil && a.SuspectFile != "" {
		if a.Confidence == "high" {
			fmt.Fprintf(&b, " The stack runs through %s, which this deploy changed.", a.SuspectFile)
		} else {
			fmt.Fprintf(&b, " The stack starts in %s.", a.SuspectFile)
		}
	}
	return b.String(), nil
}

// Claude asks Claude for a summary through the Anthropic API. It is optional:
// set ANTHROPIC_API_KEY (or sign in with `ant auth login`) and choose a model.
// Any failure falls back to the template, so tickets never wait on it.
type Claude struct {
	Model     string
	MaxTokens int64
	client    anthropic.Client
}

// NewClaude builds the summarizer. model is required; pass the model id you
// want to use, as listed in Anthropic's docs.
func NewClaude(model, apiKey string, opts ...option.RequestOption) (*Claude, error) {
	if model == "" {
		return nil, errors.New("summary: set a model id (DW_SUMMARY_MODEL)")
	}
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	return &Claude{Model: model, MaxTokens: 1024, client: anthropic.NewClient(opts...)}, nil
}

const systemPrompt = `You write the summary at the top of an incident ticket that was opened automatically after a deploy.
Write two or three plain sentences for the engineer who will pick it up: what is failing, how likely it is that the deploy caused it, and where to look first.
Use only the facts given. Do not invent causes, file names or numbers. No headings, no lists.`

func (c *Claude) Summarize(ctx context.Context, d deploy.Deploy, is *triage.Issue) (string, error) {
	facts := fmt.Sprintf("Service: %s\nDeploy: %s (previous %s, strategy %s)\nStatus: %s\nPriority: %s\nOccurrences: %d (%.1f per minute, %.1f per minute before the deploy)\nUsers affected: %d\nReasons: %s\nMessage: %s\nStack:\n%s",
		d.Service, d.Version, d.PreviousVersion, d.Strategy, is.Status, is.Priority, is.Count, is.RatePerMin, is.BaselineRate,
		is.AffectedUsers, strings.Join(is.Reasons, "; "), is.Sample.Message, truncate(is.Sample.Stack, 4000))
	if a := is.Assignment; a != nil {
		facts += fmt.Sprintf("\nOwnership: %s", strings.Join(a.Reasons, "; "))
	}
	msg, err := c.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     c.Model,
		MaxTokens: c.MaxTokens,
		System:    []anthropic.TextBlockParam{{Text: systemPrompt}},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(facts)),
		},
	})
	if err != nil {
		return Template{}.Summarize(ctx, d, is)
	}
	if msg.StopReason == anthropic.StopReasonRefusal {
		return Template{}.Summarize(ctx, d, is)
	}
	var out strings.Builder
	for _, block := range msg.Content {
		if t, ok := block.AsAny().(anthropic.TextBlock); ok {
			out.WriteString(t.Text)
		}
	}
	if s := strings.TrimSpace(out.String()); s != "" {
		return s, nil
	}
	return Template{}.Summarize(ctx, d, is)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n..."
}
