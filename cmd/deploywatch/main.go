// Command deploywatch watches logs after a deploy and routes new errors to their owners.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/config"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/demo"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/fingerprint"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/logs"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/owners"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/rollback"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/server"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/watcher"
)

var version = "dev"

const usage = `deploywatch: watch logs after a deploy and route new errors to their owners.

Usage:
  deploywatch serve    [-config deploy-watch.yaml] [-addr :8080]
  deploywatch watch    -config deploy-watch.yaml -deploy deploy.json [-format md|json] [-fail-on P0]
  deploywatch triage   (-logs app.jsonl | -loki URL) -deploy deploy.json [-git DIR] [-codeowners FILE] [-format md|json]
  deploywatch simulate [-export DIR]
  deploywatch version

serve     runs the HTTP API. Without -config it serves the built-in demo only.
watch     watches one deploy in the foreground (handy as a CI/CD step).
triage    analyses a log file offline: no Loki, no tickets. Used by the Claude Code skill.
simulate  replays a sample deploy with a fast-forwarded clock.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	var err error
	code := 0
	switch os.Args[1] {
	case "serve":
		err = serve(ctx, log, os.Args[2:])
	case "watch":
		code, err = watchCmd(ctx, log, os.Args[2:])
	case "triage":
		code, err = triageCmd(ctx, os.Args[2:])
	case "simulate":
		err = simulate(ctx, os.Args[2:])
	case "version":
		fmt.Println(version)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func serve(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", os.Getenv("DW_CONFIG"), "config file (empty: demo mode)")
	addr := fs.String("addr", ":"+envOr("PORT", "8080"), "listen address")
	fs.Parse(args)

	var w *watcher.Watcher
	if *cfgPath != "" {
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			return err
		}
		if w, err = cfg.Build(log); err != nil {
			return err
		}
		log.Info("watching deploys", "services", len(cfg.Services), "sinks", len(w.Sinks))
	} else {
		log.Info("no config given: serving the demo only")
	}
	token := os.Getenv("DW_API_TOKEN")
	if w != nil && token == "" {
		log.Warn("DW_API_TOKEN is not set: anyone who can reach this port can start watches")
	}
	srv := &http.Server{Addr: *addr, Handler: server.New(ctx, w, token, log).Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	log.Info("listening", "addr", *addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func readDeploy(path string) (deploy.Deploy, error) {
	var d deploy.Deploy
	var r io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return d, err
		}
		defer f.Close()
		r = f
	}
	if err := json.NewDecoder(r).Decode(&d); err != nil {
		return d, fmt.Errorf("deploy file: %w", err)
	}
	return d, d.Validate()
}

func watchCmd(ctx context.Context, log *slog.Logger, args []string) (int, error) {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	cfgPath := fs.String("config", "deploy-watch.yaml", "config file")
	deployPath := fs.String("deploy", "-", "deploy event JSON (- for stdin)")
	format := fs.String("format", "md", "md or json")
	failOn := fs.String("fail-on", "", "exit 3 if an issue at this priority or higher is found (P0, P1, P2)")
	fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return 0, err
	}
	w, err := cfg.Build(log)
	if err != nil {
		return 0, err
	}
	d, err := readDeploy(*deployPath)
	if err != nil {
		return 0, err
	}
	rep, err := w.Run(ctx, d, nil)
	if err != nil && rep == nil {
		return 0, err
	}
	return finish(rep, *format, *failOn)
}

func triageCmd(ctx context.Context, args []string) (int, error) {
	fs := flag.NewFlagSet("triage", flag.ExitOnError)
	logPath := fs.String("logs", "", "JSON-lines log file covering before and after the deploy")
	lokiURL := fs.String("loki", os.Getenv("LOKI_URL"), "read logs from this Loki instead of -logs (LOKI_USERNAME, LOKI_PASSWORD, LOKI_TENANT for auth)")
	lokiQuery := fs.String("loki-query", "", "LogQL template; {{service}} is replaced (default: error lines for the service label)")
	gitDir := fs.String("git", "", "local clone: read changed files with git log and authors with git blame")
	deployPath := fs.String("deploy", "-", "deploy event JSON (- for stdin)")
	coPath := fs.String("codeowners", "", "CODEOWNERS file (default: CODEOWNERS in -git, if present)")
	criticality := fs.String("criticality", triage.Normal, "service criticality: critical, high, normal, low")
	team := fs.String("team", "", "fallback team")
	baseline := fs.Duration("baseline", time.Hour, "window before the deploy")
	window := fs.Duration("window", 30*time.Minute, "window after the deploy")
	strip := fs.String("strip-prefix", "", "comma-separated path prefixes to strip from stack frames")
	format := fs.String("format", "md", "md or json")
	failOn := fs.String("fail-on", "", "exit 3 if an issue at this priority or higher is found")
	fs.Parse(args)
	var src logs.Source
	switch {
	case *logPath != "":
		src = &logs.File{Path: *logPath}
	case *lokiURL != "":
		src = &logs.Loki{BaseURL: *lokiURL, LogQL: *lokiQuery, TenantID: os.Getenv("LOKI_TENANT"),
			Username: os.Getenv("LOKI_USERNAME"), Password: os.Getenv("LOKI_PASSWORD")}
	default:
		return 0, errors.New("triage: pass -logs FILE or -loki URL")
	}
	d, err := readDeploy(*deployPath)
	if err != nil {
		return 0, err
	}
	a := &owners.Assigner{}
	var changes deploy.ChangeSource
	if *gitDir != "" {
		changes = &deploy.LocalGit{Dir: *gitDir}
		a.Blamer = &owners.GitBlame{Dir: *gitDir}
		if *coPath == "" {
			for _, c := range []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"} {
				if _, err := os.Stat(filepath.Join(*gitDir, c)); err == nil {
					*coPath = filepath.Join(*gitDir, c)
					break
				}
			}
		}
	}
	if *coPath != "" {
		co, err := owners.LoadCodeOwners(*coPath)
		if err != nil {
			return 0, err
		}
		a.CodeOwners = co
	}
	var prefixes []string
	if *strip != "" {
		prefixes = strings.Split(*strip, ",")
	}
	w := &watcher.Watcher{
		Source:   src,
		Changes:  changes,
		Assigner: a,
		Clock:    watcher.NewFakeClock(d.At.Add(*window)),
		Baseline: *baseline,
		Window:   *window,
		Interval: *window,
		FP:       fingerprint.Options{StripPrefixes: prefixes},
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Services: map[string]watcher.Service{d.Service: {Name: d.Service, Criticality: *criticality, Team: *team,
			Rollback: rollback.Policy{Mode: "recommend"}}},
	}
	rep, err := w.Run(ctx, d, nil)
	if err != nil {
		return 0, err
	}
	return finish(rep, *format, *failOn)
}

func finish(rep *watcher.Report, format, failOn string) (int, error) {
	if format == "json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return 0, err
		}
	} else {
		fmt.Print(watcher.Markdown(rep))
	}
	if failOn != "" {
		for _, is := range rep.Issues {
			if is.Priority != "" && triage.Rank(is.Priority) <= triage.Rank(failOn) {
				return 3, nil
			}
		}
	}
	return 0, nil
}

// simulate replays the demo deploy, or with -export writes its logs, deploy
// event and CODEOWNERS to a folder so you can try `triage` on them.
func simulate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("simulate", flag.ExitOnError)
	export := fs.String("export", "", "write app.jsonl, deploy.json and CODEOWNERS to this folder instead of running")
	fs.Parse(args)
	if *export == "" {
		_, err := demo.Run(ctx, os.Stdout, isTTY())
		return err
	}
	if err := os.MkdirAll(*export, 0o755); err != nil {
		return err
	}
	var lines bytes.Buffer
	enc := json.NewEncoder(&lines)
	for _, e := range demo.Logs(demo.DefaultTime) {
		enc.Encode(map[string]any{"time": e.Time, "service": e.Service, "level": e.Level,
			"msg": e.Message, "stack": e.Stack, "user_id": e.UserID})
	}
	d, _ := json.MarshalIndent(demo.Deploy(demo.DefaultTime), "", "  ")
	for name, body := range map[string][]byte{"app.jsonl": lines.Bytes(), "deploy.json": d, "CODEOWNERS": []byte(demo.CodeOwners)} {
		if err := os.WriteFile(filepath.Join(*export, name), body, 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("wrote %s/{app.jsonl,deploy.json,CODEOWNERS}. Try:\n  deploywatch triage -logs %[1]s/app.jsonl -deploy %[1]s/deploy.json -codeowners %[1]s/CODEOWNERS -criticality critical\n", *export)
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func isTTY() bool {
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == ""
}
