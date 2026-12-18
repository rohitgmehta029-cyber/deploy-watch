package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/demo"
)

// TestTriageCommand runs the offline triage on the demo logs written to a file,
// the same path the Claude Code skill uses.
func TestTriageCommand(t *testing.T) {
	dir := t.TempDir()
	at := demo.DefaultTime
	lf, _ := os.Create(filepath.Join(dir, "app.jsonl"))
	bw := bufio.NewWriter(lf)
	enc := json.NewEncoder(bw)
	for _, e := range demo.Logs(at) {
		enc.Encode(map[string]any{"time": e.Time, "service": e.Service, "level": e.Level, "msg": e.Message, "stack": e.Stack, "user_id": e.UserID})
	}
	bw.Flush()
	lf.Close()
	d := demo.Deploy(at)
	db, _ := json.Marshal(d)
	os.WriteFile(filepath.Join(dir, "deploy.json"), db, 0o600)
	os.WriteFile(filepath.Join(dir, "CODEOWNERS"), []byte(demo.CodeOwners), 0o600)

	out := captureStdout(t, func() {
		code, err := triageCmd(context.Background(), []string{
			"-logs", filepath.Join(dir, "app.jsonl"), "-deploy", filepath.Join(dir, "deploy.json"),
			"-codeowners", filepath.Join(dir, "CODEOWNERS"), "-criticality", "critical", "-fail-on", "P0"})
		if err != nil || code != 3 {
			t.Fatalf("code=%d err=%v", code, err)
		}
	})
	for _, want := range []string{"rollback_recommended", "| P0 | new |", "asha", "older error(s) were left out"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		var sb strings.Builder
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			sb.WriteString(sc.Text() + "\n")
		}
		done <- sb.String()
	}()
	fn()
	w.Close()
	os.Stdout = old
	return <-done
}

// TestTriageWithLocalGit checks that -git finds the changed files, CODEOWNERS
// and the commit author from a real repository.
func TestTriageWithLocalGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=x", "GIT_COMMITTER_NAME=x", "GIT_COMMITTER_EMAIL=ci@example.dev")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, body string) {
		os.MkdirAll(filepath.Join(repo, filepath.Dir(path)), 0o755)
		os.WriteFile(filepath.Join(repo, path), []byte(body), 0o644)
	}
	git("init", "-q", "-b", "main")
	write(".github/CODEOWNERS", "*  @acme/platform\ninternal/pricing/  @acme/pricing\n")
	write("internal/pricing/discount.go", "package pricing\n")
	git("add", ".")
	git("-c", "user.email=old@example.dev", "commit", "-qm", "base")
	prev := git("rev-parse", "HEAD")
	write("internal/pricing/discount.go", "package pricing\n\nfunc ApplyDiscount() {}\n")
	git("add", ".")
	git("-c", "user.email=dev@example.dev", "commit", "-qm", "new discount rule")
	head := git("rev-parse", "HEAD")

	at := demo.DefaultTime
	dir := t.TempDir()
	var sb strings.Builder
	for i := 0; i < 30; i++ {
		ts := at.Add(time.Duration(i) * time.Minute / 2).Format(time.RFC3339)
		fmt.Fprintf(&sb, `{"time":%q,"service":"shop","level":"error","msg":"panic: nil map write","stack":"goroutine 1 [running]:\nshop/internal/pricing.ApplyDiscount()\n\t/app/internal/pricing/discount.go:3 +0x1d","user_id":"u%d"}`+"\n", ts, i)
	}
	os.WriteFile(filepath.Join(dir, "app.jsonl"), []byte(sb.String()), 0o600)
	dj := fmt.Sprintf(`{"service":"shop","version":"v2","previous_version":"v1","commit":%q,"previous_commit":%q,"at":%q}`,
		head, prev, at.Format(time.RFC3339))
	os.WriteFile(filepath.Join(dir, "deploy.json"), []byte(dj), 0o600)

	out := captureStdout(t, func() {
		if _, err := triageCmd(context.Background(), []string{"-logs", filepath.Join(dir, "app.jsonl"),
			"-deploy", filepath.Join(dir, "deploy.json"), "-git", repo, "-strip-prefix", "/app/", "-format", "json"}); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{`"internal/pricing/discount.go"`, "dev@example.dev", "@acme/pricing"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %s:\n%s", want, out)
		}
	}
}
