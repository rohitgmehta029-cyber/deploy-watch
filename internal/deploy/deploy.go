// Package deploy describes a deployment and finds what changed in it.
package deploy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// Change is one file touched by the deploy, with the last commit that touched it.
type Change struct {
	Path   string `json:"path"`
	Author string `json:"author,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// Deploy is what your CD pipeline sends when a release goes out.
type Deploy struct {
	ID              string    `json:"id"`
	Service         string    `json:"service"`
	Environment     string    `json:"environment,omitempty"`
	Version         string    `json:"version"`
	PreviousVersion string    `json:"previous_version,omitempty"`
	Commit          string    `json:"commit,omitempty"`
	PreviousCommit  string    `json:"previous_commit,omitempty"`
	Repo            string    `json:"repo,omitempty"` // owner/name on GitHub
	Strategy        string    `json:"strategy,omitempty"`
	At              time.Time `json:"at"`
	// Changes may be sent with the event. If empty, a ChangeSource fills it.
	Changes []Change `json:"changes,omitempty"`
}

// Validate checks the fields the watcher cannot work without.
func (d *Deploy) Validate() error {
	var errs []error
	if d.Service == "" {
		errs = append(errs, errors.New("service is required"))
	}
	if d.Version == "" {
		errs = append(errs, errors.New("version is required"))
	}
	if d.At.IsZero() {
		d.At = time.Now().UTC()
	}
	if d.ID == "" {
		d.ID = d.Service + "@" + d.Version
	}
	return errors.Join(errs...)
}

// ChangeSource lists the files a deploy changed.
type ChangeSource interface {
	Changes(ctx context.Context, d Deploy) ([]Change, error)
}

// Changed returns the deploy's own change list, or asks the source.
func Changed(ctx context.Context, d Deploy, src ChangeSource) ([]Change, error) {
	if len(d.Changes) > 0 || src == nil {
		return d.Changes, nil
	}
	return src.Changes(ctx, d)
}

// GitHub reads changes from the compare API between the previous and the new commit.
type GitHub struct {
	Token   string
	BaseURL string // default https://api.github.com
	Client  *http.Client
	// MaxCommits caps per-commit lookups used to find each file's author.
	MaxCommits int
}

func (g *GitHub) get(ctx context.Context, path string, out any) error {
	base := g.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if g.Token != "" {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	c := g.Client
	if c == nil {
		c = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github %s: status %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (g *GitHub) Changes(ctx context.Context, d Deploy) ([]Change, error) {
	if d.Repo == "" || d.Commit == "" || d.PreviousCommit == "" {
		return nil, errors.New("github changes: repo, commit and previous_commit are required")
	}
	var cmp struct {
		Commits []struct {
			SHA string `json:"sha"`
		} `json:"commits"`
		Files []struct {
			Filename string `json:"filename"`
		} `json:"files"`
	}
	if err := g.get(ctx, fmt.Sprintf("/repos/%s/compare/%s...%s", d.Repo, d.PreviousCommit, d.Commit), &cmp); err != nil {
		return nil, err
	}
	byPath := map[string]Change{}
	for _, f := range cmp.Files {
		byPath[f.Filename] = Change{Path: f.Filename}
	}
	max := g.MaxCommits
	if max <= 0 {
		max = 50
	}
	// Walk commits oldest to newest so the newest author of a file wins.
	start := 0
	if len(cmp.Commits) > max {
		start = len(cmp.Commits) - max
	}
	for _, c := range cmp.Commits[start:] {
		var commit struct {
			SHA    string `json:"sha"`
			Author *struct {
				Login string `json:"login"`
			} `json:"author"`
			Commit struct {
				Author struct {
					Email string `json:"email"`
				} `json:"author"`
			} `json:"commit"`
			Files []struct {
				Filename string `json:"filename"`
			} `json:"files"`
		}
		if err := g.get(ctx, fmt.Sprintf("/repos/%s/commits/%s", d.Repo, c.SHA), &commit); err != nil {
			return nil, err
		}
		author := commit.Commit.Author.Email
		if commit.Author != nil && commit.Author.Login != "" {
			author = commit.Author.Login
		}
		for _, f := range commit.Files {
			byPath[f.Filename] = Change{Path: f.Filename, Author: author, Commit: commit.SHA}
		}
	}
	out := make([]Change, 0, len(byPath))
	for _, c := range byPath {
		out = append(out, c)
	}
	return out, nil
}

// LocalGit reads changes from a local clone with git log.
type LocalGit struct {
	Dir string
}

func (l *LocalGit) Changes(ctx context.Context, d Deploy) ([]Change, error) {
	if d.Commit == "" || d.PreviousCommit == "" {
		return nil, errors.New("git changes: commit and previous_commit are required")
	}
	cmd := exec.CommandContext(ctx, "git", "-C", l.Dir, "log", "--reverse", "--name-only",
		"--format=@@%H %ae", d.PreviousCommit+".."+d.Commit)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}
	return ParseGitLog(out), nil
}

// ParseGitLog reads `git log --name-only --format=@@%H %ae` output. Later
// commits overwrite earlier ones, so pass it oldest first (--reverse).
func ParseGitLog(out []byte) []Change {
	byPath := map[string]Change{}
	var order []string
	var sha, author string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if ln == "" {
			continue
		}
		if strings.HasPrefix(ln, "@@") {
			parts := strings.SplitN(strings.TrimPrefix(ln, "@@"), " ", 2)
			sha = parts[0]
			author = ""
			if len(parts) == 2 {
				author = parts[1]
			}
			continue
		}
		if _, ok := byPath[ln]; !ok {
			order = append(order, ln)
		}
		byPath[ln] = Change{Path: ln, Author: author, Commit: sha}
	}
	res := make([]Change, 0, len(order))
	for _, p := range order {
		res = append(res, byPath[p])
	}
	return res
}
