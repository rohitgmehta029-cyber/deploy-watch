// Package owners works out who should look at an error: the team that owns the
// code, the person who last changed it, and who is on call right now.
package owners

import (
	"bufio"
	"io"
	"os"
	"regexp"
	"strings"
)

// Rule is one line of a CODEOWNERS file.
type Rule struct {
	Pattern string
	Owners  []string
	re      *regexp.Regexp
}

// CodeOwners holds parsed rules. As on GitHub, the last matching rule wins.
type CodeOwners struct {
	Rules []Rule
}

// LoadCodeOwners reads a CODEOWNERS file from disk.
func LoadCodeOwners(path string) (*CodeOwners, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseCodeOwners(f)
}

// ParseCodeOwners parses CODEOWNERS syntax: "pattern @owner @org/team email".
func ParseCodeOwners(r io.Reader) (*CodeOwners, error) {
	co := &CodeOwners{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		if i := strings.Index(ln, " #"); i >= 0 {
			ln = strings.TrimSpace(ln[:i])
		}
		fields := strings.Fields(ln)
		if len(fields) == 0 {
			continue
		}
		re, err := patternToRegexp(fields[0])
		if err != nil {
			continue
		}
		co.Rules = append(co.Rules, Rule{Pattern: fields[0], Owners: fields[1:], re: re})
	}
	return co, sc.Err()
}

// Owners returns the owners of a repo-relative path and the pattern that matched.
func (c *CodeOwners) Owners(path string) ([]string, string) {
	if c == nil {
		return nil, ""
	}
	path = strings.TrimPrefix(path, "/")
	for i := len(c.Rules) - 1; i >= 0; i-- {
		if c.Rules[i].re.MatchString(path) {
			return c.Rules[i].Owners, c.Rules[i].Pattern
		}
	}
	return nil, ""
}

// patternToRegexp follows gitignore-style rules, as GitHub does for CODEOWNERS.
func patternToRegexp(p string) (*regexp.Regexp, error) {
	anchored := strings.HasPrefix(p, "/")
	p = strings.TrimPrefix(p, "/")
	dirOnly := strings.HasSuffix(p, "/")
	p = strings.TrimSuffix(p, "/")
	if strings.Contains(p, "/") {
		anchored = true
	}
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		switch c := p[i]; c {
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				// "**/" matches zero or more directories; a bare "**" matches anything.
				if i+2 < len(p) && p[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 2
				} else {
					b.WriteString(".*")
					i++
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	body := b.String()
	if p == "*" {
		return regexp.Compile(`^.*$`)
	}
	prefix := "^(?:.*/)?"
	if anchored {
		prefix = "^"
	}
	suffix := "(?:/.*)?$"
	if dirOnly {
		suffix = "/.*$"
	}
	return regexp.Compile(prefix + body + suffix)
}
