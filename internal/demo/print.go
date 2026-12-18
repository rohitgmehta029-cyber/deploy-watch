package demo

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/watcher"
)

// Run plays the demo deploy with a fast-forwarded clock and writes a
// readable transcript to w.
func Run(ctx context.Context, w io.Writer, color bool) (*watcher.Report, error) {
	at := DefaultTime
	wt, _ := Watcher(at, nil)
	d := Deploy(at)
	c := palette(color)
	fmt.Fprintf(w, "%sdeploy-watch%s  %s %s -> %s (%s, critical), watching %s\n\n",
		c.bold, c.reset, d.Service, d.PreviousVersion, d.Version, d.Strategy, wt.Window)
	seen := 0
	rep, err := wt.Run(ctx, d, func(r watcher.Report) {
		for _, e := range r.Timeline[seen:] {
			fmt.Fprintf(w, "%s%s%s  %s\n", c.dim, offset(e.At, at), c.reset, colorize(e.Text, c))
		}
		seen = len(r.Timeline)
	})
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(w, "\n%sIssues%s\n", c.bold, c.reset)
	for _, is := range rep.Issues {
		prio := is.Priority
		if prio == "" {
			prio = "--"
		}
		fmt.Fprintf(w, "  %s  %-9s %5d  %-62s", colorize(prio, c), is.Status, is.Count, cut(is.Title, 62))
		if a := is.Assignment; a != nil {
			fmt.Fprintf(w, "  -> %s (%s", a.Assignee, a.Team)
			if a.OnCall != "" && a.OnCall != a.Assignee {
				fmt.Fprintf(w, ", on call %s", a.OnCall)
			}
			fmt.Fprintf(w, ", %s confidence)", a.Confidence)
		}
		fmt.Fprintln(w)
	}
	for _, is := range rep.Issues {
		if is.Assignment == nil || is.Priority != "P0" {
			continue
		}
		fmt.Fprintf(w, "\n%sWhy %s owns the %s%s\n", c.bold, is.Assignment.Assignee, is.Priority, c.reset)
		for _, r := range is.Assignment.Reasons {
			fmt.Fprintf(w, "  - %s\n", r)
		}
	}
	fmt.Fprintf(w, "\n%sVerdict:%s %s", c.bold, c.reset, colorize(string(rep.Verdict), c))
	if rep.Rollback != nil {
		fmt.Fprintf(w, " (%s)", rep.Rollback.Action)
	}
	fmt.Fprintln(w)
	return rep, nil
}

type colors struct{ bold, dim, red, yellow, cyan, green, reset string }

func palette(on bool) colors {
	if !on {
		return colors{}
	}
	return colors{"\033[1m", "\033[2m", "\033[31m", "\033[33m", "\033[36m", "\033[32m", "\033[0m"}
}

func colorize(s string, c colors) string {
	if c.reset == "" {
		return s
	}
	repl := strings.NewReplacer(
		"P0", c.red+c.bold+"P0"+c.reset,
		"P1", c.yellow+"P1"+c.reset,
		"P2", c.cyan+"P2"+c.reset,
		"rollback recommended", c.red+"rollback recommended"+c.reset,
		"rollback_recommended", c.red+c.bold+"rollback_recommended"+c.reset,
		"healthy", c.green+"healthy"+c.reset,
	)
	return repl.Replace(s)
}

func offset(t, at time.Time) string {
	d := t.Sub(at)
	sign := "+"
	if d < 0 {
		sign = "-"
		d = -d
	}
	return fmt.Sprintf("T%s%02d:%02d", sign, int(d.Minutes()), int(d.Seconds())%60)
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}
