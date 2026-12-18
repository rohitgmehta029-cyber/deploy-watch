package watcher

import (
	"fmt"
	"strings"
)

// Markdown renders a report for humans: PR comments, chat, or a terminal.
func Markdown(r *Report) string {
	var b strings.Builder
	d := r.Deploy
	fmt.Fprintf(&b, "## deploy-watch: %s %s\n\n", d.Service, d.Version)
	fmt.Fprintf(&b, "**Verdict:** %s", r.Verdict)
	if r.Rollback != nil {
		fmt.Fprintf(&b, " · **Rollback:** %s (%s)", r.Rollback.Action, r.Rollback.Reason)
	}
	b.WriteString("\n\n")
	var ticketed, existing int
	for _, is := range r.Issues {
		if is.Priority != "" {
			ticketed++
		} else {
			existing++
		}
	}
	if ticketed == 0 {
		b.WriteString("No new or regressed errors.")
		if existing > 0 {
			fmt.Fprintf(&b, " %d error(s) were already happening before the deploy.", existing)
		}
		b.WriteString("\n")
	} else {
		b.WriteString("| Priority | Status | Issue | Count | Users | Suggested owner |\n|---|---|---|---|---|---|\n")
		for _, is := range r.Issues {
			if is.Priority == "" {
				continue
			}
			owner := "-"
			if a := is.Assignment; a != nil && a.Assignee != "" {
				owner = fmt.Sprintf("%s (%s, %s)", a.Assignee, a.Team, a.Confidence)
			}
			fmt.Fprintf(&b, "| %s | %s | `%s` | %d | %d | %s |\n", is.Priority, is.Status, strings.ReplaceAll(is.Title, "|", "\\|"), is.Count, is.AffectedUsers, owner)
		}
		if existing > 0 {
			fmt.Fprintf(&b, "\n%d older error(s) were left out: they happened at the same rate before the deploy.\n", existing)
		}
		for _, is := range r.Issues {
			if is.Priority == "" {
				continue
			}
			fmt.Fprintf(&b, "\n### %s %s\n", is.Priority, is.Title)
			if is.Summary != "" {
				b.WriteString(is.Summary + "\n")
			}
			for _, why := range is.Reasons {
				b.WriteString("- " + why + "\n")
			}
			if a := is.Assignment; a != nil {
				for _, why := range a.Reasons {
					b.WriteString("- " + why + "\n")
				}
			}
			for _, t := range is.Tickets {
				if t.URL != "" {
					fmt.Fprintf(&b, "- ticket: %s\n", t.URL)
				}
			}
		}
	}
	if len(r.Errors) > 0 {
		b.WriteString("\n**Problems while watching**\n")
		for _, e := range r.Errors {
			b.WriteString("- " + e + "\n")
		}
	}
	return b.String()
}
