package owners

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/fingerprint"
)

// Person links the different names one engineer has across tools.
type Person struct {
	Handle string   `yaml:"handle" json:"handle"`
	Name   string   `yaml:"name" json:"name,omitempty"`
	Team   string   `yaml:"team" json:"team,omitempty"`
	Emails []string `yaml:"emails" json:"emails,omitempty"`
	GitHub string   `yaml:"github" json:"github,omitempty"`
	Slack  string   `yaml:"slack" json:"slack,omitempty"`
	Jira   string   `yaml:"jira" json:"jira,omitempty"`
}

// Directory resolves emails, GitHub logins and @mentions to a Person.
type Directory []Person

// Find returns the person matching any of their identifiers.
func (d Directory) Find(id string) (Person, bool) {
	id = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(id), "@"))
	if id == "" {
		return Person{}, false
	}
	for _, p := range d {
		if strings.EqualFold(p.Handle, id) || strings.EqualFold(p.GitHub, id) || strings.EqualFold(p.Slack, id) {
			return p, true
		}
		for _, e := range p.Emails {
			if strings.EqualFold(e, id) {
				return p, true
			}
		}
	}
	return Person{}, false
}

// Blamer finds who last changed a line.
type Blamer interface {
	Blame(ctx context.Context, rev, file string, line int) (string, error)
}

// GitBlame runs git blame in a local clone.
type GitBlame struct {
	Dir string
}

func (g *GitBlame) Blame(ctx context.Context, rev, file string, line int) (string, error) {
	if line <= 0 {
		return "", fmt.Errorf("blame: no line for %s", file)
	}
	args := []string{"-C", g.Dir, "blame", "--porcelain", "-L", strconv.Itoa(line) + "," + strconv.Itoa(line)}
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "--", file)
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		return "", fmt.Errorf("git blame: %w", err)
	}
	return ParseBlameAuthor(out), nil
}

// ParseBlameAuthor reads the author email from `git blame --porcelain` output.
func ParseBlameAuthor(out []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(out))
	name := ""
	for sc.Scan() {
		ln := sc.Text()
		if v, ok := strings.CutPrefix(ln, "author-mail "); ok {
			return strings.Trim(v, "<>")
		}
		if v, ok := strings.CutPrefix(ln, "author "); ok {
			name = v
		}
	}
	return name
}

// Assignment is the suggested owner for an issue, with the reasoning behind it.
type Assignment struct {
	Team          string   `json:"team,omitempty"`
	CodeOwners    []string `json:"code_owners,omitempty"`
	SuspectFile   string   `json:"suspect_file,omitempty"`
	SuspectCommit string   `json:"suspect_commit,omitempty"`
	Author        string   `json:"author,omitempty"` // who changed the suspect code
	OnCall        string   `json:"on_call,omitempty"`
	Assignee      string   `json:"assignee,omitempty"`
	Confidence    string   `json:"confidence"` // high, medium, low
	Reasons       []string `json:"reasons"`
}

// Assigner combines CODEOWNERS, the deploy diff, git blame and on-call.
type Assigner struct {
	CodeOwners *CodeOwners
	People     Directory
	Blamer     Blamer
	OnCall     OnCall
	// TeamAliases maps CODEOWNERS team handles to on-call team names,
	// for example "@acme/pricing-eng" -> "pricing".
	TeamAliases map[string]string
	// DefaultTeam is used when nothing else points anywhere (usually the service's team).
	DefaultTeam string
}

// Assign suggests an owner for an error signature seen after deploy d.
func (a *Assigner) Assign(ctx context.Context, sig fingerprint.Signature, d deploy.Deploy, changes []deploy.Change, now time.Time) Assignment {
	as := Assignment{Confidence: "low"}
	changed := map[string]deploy.Change{}
	for _, c := range changes {
		changed[c.Path] = c
	}

	// 1. The stack passes through a file this deploy changed: strongest signal.
	for i, f := range sig.Frames {
		c, ok := changed[f.File]
		if !ok {
			continue
		}
		as.SuspectFile = f.File
		as.SuspectCommit = c.Commit
		as.Confidence = "high"
		depth := "top frame"
		if i > 0 {
			depth = fmt.Sprintf("frame %d", i+1)
		}
		as.Reasons = append(as.Reasons, fmt.Sprintf("stack %s is in %s, which changed in this deploy", depth, f.File))
		if c.Author != "" {
			as.Author = a.handle(c.Author)
			as.Reasons = append(as.Reasons, fmt.Sprintf("%s made the last change to it (%s)", as.Author, short(c.Commit)))
		}
		break
	}

	// 2. Otherwise fall back to the top in-app frame and git blame.
	if as.SuspectFile == "" && len(sig.Frames) > 0 {
		f := sig.Frames[0]
		as.SuspectFile = f.File
		as.Confidence = "medium"
		as.Reasons = append(as.Reasons, fmt.Sprintf("top in-app frame is %s, which this deploy did not change (likely an older bug)", f.File))
		if a.Blamer != nil {
			if who, err := a.Blamer.Blame(ctx, d.Commit, f.File, f.Line); err == nil && who != "" {
				as.Author = a.handle(who)
				as.Reasons = append(as.Reasons, fmt.Sprintf("git blame: %s last changed line %d", as.Author, f.Line))
			}
		}
	}

	// 3. CODEOWNERS gives the team.
	if as.SuspectFile != "" {
		if owners, pattern := a.CodeOwners.Owners(as.SuspectFile); len(owners) > 0 {
			as.CodeOwners = owners
			as.Team = a.teamOf(owners[0])
			as.Reasons = append(as.Reasons, fmt.Sprintf("CODEOWNERS %q assigns it to %s", pattern, strings.Join(owners, " ")))
		}
	}
	if as.Team == "" && as.Author != "" {
		if p, ok := a.People.Find(as.Author); ok && p.Team != "" {
			as.Team = p.Team
			as.Reasons = append(as.Reasons, fmt.Sprintf("%s is on the %s team", as.Author, p.Team))
		}
	}
	if as.Team == "" && a.DefaultTeam != "" {
		as.Team = a.DefaultTeam
		as.Reasons = append(as.Reasons, fmt.Sprintf("no code owner found, so it goes to the service's team, %s", a.DefaultTeam))
	}

	// 4. On-call for that team.
	if as.Team != "" && a.OnCall != nil {
		if who, err := a.OnCall.Who(ctx, as.Team, now); err == nil && who != "" {
			as.OnCall = a.handle(who)
			as.Reasons = append(as.Reasons, fmt.Sprintf("%s is on call for %s", as.OnCall, as.Team))
		}
	}

	// The author of the suspect change gets it when we are confident;
	// otherwise the person on call triages it.
	switch {
	case as.Confidence == "high" && as.Author != "":
		as.Assignee = as.Author
	case as.OnCall != "":
		as.Assignee = as.OnCall
	case as.Author != "":
		as.Assignee = as.Author
	case len(as.CodeOwners) > 0:
		as.Assignee = as.CodeOwners[0]
	}
	return as
}

func (a *Assigner) handle(id string) string {
	if p, ok := a.People.Find(id); ok {
		return p.Handle
	}
	return strings.TrimPrefix(id, "@")
}

func (a *Assigner) teamOf(owner string) string {
	if t, ok := a.TeamAliases[owner]; ok {
		return t
	}
	if p, ok := a.People.Find(owner); ok && !strings.Contains(owner, "/") {
		return p.Team
	}
	o := strings.TrimPrefix(owner, "@")
	if i := strings.LastIndex(o, "/"); i >= 0 {
		return o[i+1:]
	}
	return o
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	if sha == "" {
		return "commit unknown"
	}
	return sha
}
