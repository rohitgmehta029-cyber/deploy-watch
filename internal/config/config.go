// Package config loads deploy-watch.yaml and builds a watcher from it.
package config

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/fingerprint"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/logs"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/owners"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/rollback"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/sink"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/summary"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/triage"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/watcher"
)

// Config mirrors deploy-watch.yaml. ${VAR} references are read from the environment.
type Config struct {
	LogSource struct {
		Type string `yaml:"type"` // loki (default) or file
		Loki struct {
			URL      string `yaml:"url"`
			Query    string `yaml:"query"`
			TenantID string `yaml:"tenant_id"`
			Username string `yaml:"username"`
			Password string `yaml:"password"`
			Limit    int    `yaml:"limit"`
		} `yaml:"loki"`
		File struct {
			Path string `yaml:"path"`
		} `yaml:"file"`
	} `yaml:"log_source"`

	Changes struct {
		Type   string `yaml:"type"` // github, git or none (changes come with the deploy event)
		GitHub struct {
			Token   string `yaml:"token"`
			BaseURL string `yaml:"base_url"`
		} `yaml:"github"`
		Git struct {
			Dir string `yaml:"dir"`
		} `yaml:"git"`
	} `yaml:"changes"`

	Ownership struct {
		CodeOwners    string            `yaml:"codeowners"`
		GitBlameDir   string            `yaml:"git_blame_dir"`
		StripPrefixes []string          `yaml:"strip_prefixes"`
		TeamAliases   map[string]string `yaml:"team_aliases"`
		People        owners.Directory  `yaml:"people"`
	} `yaml:"ownership"`

	OnCall struct {
		Type      string          `yaml:"type"` // schedule (default) or pagerduty
		Schedule  owners.Schedule `yaml:"schedule"`
		PagerDuty struct {
			Token    string            `yaml:"token"`
			Policies map[string]string `yaml:"policies"`
		} `yaml:"pagerduty"`
	} `yaml:"oncall"`

	Watch struct {
		Baseline time.Duration `yaml:"baseline"`
		Window   time.Duration `yaml:"window"`
		Interval time.Duration `yaml:"interval"`
		Settle   time.Duration `yaml:"settle"`
	} `yaml:"watch"`

	Policy *triage.Policy `yaml:"policy"`

	Services []struct {
		Name        string          `yaml:"name"`
		Criticality string          `yaml:"criticality"`
		Team        string          `yaml:"team"`
		Rollback    rollback.Policy `yaml:"rollback"`
	} `yaml:"services"`

	Sinks []SinkConfig `yaml:"sinks"`

	Summary struct {
		Provider string `yaml:"provider"` // template (default) or claude
		Model    string `yaml:"model"`
		APIKey   string `yaml:"api_key"`
	} `yaml:"summary"`
}

// SinkConfig is one entry under sinks:.
type SinkConfig struct {
	Type       string            `yaml:"type"` // log, github, jira, slack, webhook
	Repo       string            `yaml:"repo"`
	Token      string            `yaml:"token"`
	Labels     []string          `yaml:"labels"`
	BaseURL    string            `yaml:"base_url"`
	Email      string            `yaml:"email"`
	Project    string            `yaml:"project"`
	IssueType  string            `yaml:"issue_type"`
	Priorities map[string]string `yaml:"priorities"`
	WebhookURL string            `yaml:"webhook_url"`
	URL        string            `yaml:"url"`
	Headers    map[string]string `yaml:"headers"`
}

// Load reads and parses a config file.
func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Parse(f)
}

// Parse reads YAML, expanding ${VAR} from the environment first.
func Parse(r io.Reader) (*Config, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	expanded := os.Expand(string(raw), func(k string) string { return os.Getenv(k) })
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(expanded))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config: %w", err)
	}
	return &c, c.validate()
}

func (c *Config) validate() error {
	var errs []error
	switch c.LogSource.Type {
	case "", "loki":
		if c.LogSource.Loki.URL == "" {
			errs = append(errs, errors.New("log_source.loki.url is required"))
		}
	case "file":
		if c.LogSource.File.Path == "" {
			errs = append(errs, errors.New("log_source.file.path is required"))
		}
	default:
		errs = append(errs, fmt.Errorf("log_source.type %q is not supported (loki, file)", c.LogSource.Type))
	}
	for i, s := range c.Services {
		switch s.Criticality {
		case "", triage.Critical, triage.High, triage.Normal, triage.Low:
		default:
			errs = append(errs, fmt.Errorf("services[%d].criticality %q: use critical, high, normal or low", i, s.Criticality))
		}
		if s.Rollback.Mode == "auto" && s.Rollback.HookURL == "" {
			errs = append(errs, fmt.Errorf("services[%d] (%s): rollback mode auto needs hook_url", i, s.Name))
		}
	}
	for i, s := range c.Sinks {
		var missing []string
		switch s.Type {
		case "log":
		case "github":
			missing = need(missing, s.Repo, "repo", s.Token, "token")
		case "jira":
			missing = need(missing, s.BaseURL, "base_url", s.Email, "email", s.Token, "token", s.Project, "project")
		case "slack":
			missing = need(missing, s.WebhookURL, "webhook_url")
		case "webhook":
			missing = need(missing, s.URL, "url")
		default:
			errs = append(errs, fmt.Errorf("sinks[%d].type %q is not supported", i, s.Type))
		}
		if len(missing) > 0 {
			errs = append(errs, fmt.Errorf("sinks[%d] (%s) is missing %s", i, s.Type, strings.Join(missing, ", ")))
		}
	}
	if c.Summary.Provider == "claude" && c.Summary.Model == "" {
		errs = append(errs, errors.New("summary.model is required when summary.provider is claude"))
	}
	return errors.Join(errs...)
}

func need(missing []string, kv ...string) []string {
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == "" {
			missing = append(missing, kv[i+1])
		}
	}
	return missing
}

// Build turns the config into a ready watcher.
func (c *Config) Build(log *slog.Logger) (*watcher.Watcher, error) {
	w := &watcher.Watcher{
		Log:         log,
		Baseline:    c.Watch.Baseline,
		Window:      c.Watch.Window,
		Interval:    c.Watch.Interval,
		SettleDelay: c.Watch.Settle,
		FP:          fingerprint.Options{StripPrefixes: c.Ownership.StripPrefixes},
		Services:    map[string]watcher.Service{},
	}
	if c.Policy != nil {
		w.Policy = *c.Policy
	} else {
		w.Policy = triage.DefaultPolicy()
	}

	switch c.LogSource.Type {
	case "file":
		w.Source = &logs.File{Path: c.LogSource.File.Path}
	default:
		l := c.LogSource.Loki
		w.Source = &logs.Loki{BaseURL: l.URL, LogQL: l.Query, TenantID: l.TenantID, Username: l.Username, Password: l.Password, Limit: l.Limit}
	}

	switch c.Changes.Type {
	case "github":
		w.Changes = &deploy.GitHub{Token: c.Changes.GitHub.Token, BaseURL: c.Changes.GitHub.BaseURL}
	case "git":
		w.Changes = &deploy.LocalGit{Dir: c.Changes.Git.Dir}
	}

	a := &owners.Assigner{People: c.Ownership.People, TeamAliases: c.Ownership.TeamAliases}
	if c.Ownership.CodeOwners != "" {
		co, err := owners.LoadCodeOwners(c.Ownership.CodeOwners)
		if err != nil {
			return nil, fmt.Errorf("codeowners: %w", err)
		}
		a.CodeOwners = co
	}
	if c.Ownership.GitBlameDir != "" {
		a.Blamer = &owners.GitBlame{Dir: c.Ownership.GitBlameDir}
	}
	switch c.OnCall.Type {
	case "pagerduty":
		a.OnCall = &owners.PagerDuty{Token: c.OnCall.PagerDuty.Token, Policies: c.OnCall.PagerDuty.Policies}
	default:
		if len(c.OnCall.Schedule) > 0 {
			a.OnCall = c.OnCall.Schedule
		}
	}
	w.Assigner = a

	for _, s := range c.Services {
		crit := s.Criticality
		if crit == "" {
			crit = triage.Normal
		}
		rb := s.Rollback
		if rb.Mode == "" && crit == triage.Critical {
			rb.Mode = "recommend"
		}
		w.Services[s.Name] = watcher.Service{Name: s.Name, Criticality: crit, Team: s.Team, Rollback: rb}
	}

	for _, s := range c.Sinks {
		switch s.Type {
		case "log":
			w.Sinks = append(w.Sinks, &sink.Log{W: os.Stdout})
		case "github":
			w.Sinks = append(w.Sinks, &sink.GitHubIssues{Repo: s.Repo, Token: s.Token, Labels: s.Labels, BaseURL: s.BaseURL, People: c.Ownership.People})
		case "jira":
			w.Sinks = append(w.Sinks, &sink.Jira{BaseURL: s.BaseURL, Email: s.Email, Token: s.Token, Project: s.Project, IssueType: s.IssueType, Priorities: s.Priorities, People: c.Ownership.People})
		case "slack":
			w.Sinks = append(w.Sinks, &sink.Slack{WebhookURL: s.WebhookURL, People: c.Ownership.People})
		case "webhook":
			w.Sinks = append(w.Sinks, &sink.Webhook{URL: s.URL, Headers: s.Headers})
		}
	}
	if len(w.Sinks) == 0 {
		w.Sinks = []sink.Sink{&sink.Log{W: os.Stdout}}
	}

	if c.Summary.Provider == "claude" {
		s, err := summary.NewClaude(c.Summary.Model, c.Summary.APIKey)
		if err != nil {
			return nil, err
		}
		w.Summarizer = s
	}
	return w, nil
}
