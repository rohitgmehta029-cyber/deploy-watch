// Package server is the HTTP API: CD pipelines POST deploys here, and people
// (or dashboards) read the reports.
package server

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/demo"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/deploy"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/watcher"
)

// Server holds running and finished watches in memory.
type Server struct {
	Watcher *watcher.Watcher // nil in demo-only mode
	Token   string           // bearer token for POST /v1/deploys; empty disables auth
	Log     *slog.Logger

	ctx     context.Context
	mu      sync.RWMutex
	reports map[string]watcher.Report
	order   []string
}

// New returns a server. ctx bounds every watch it starts.
func New(ctx context.Context, w *watcher.Watcher, token string, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{ctx: ctx, Watcher: w, Token: token, Log: log, reports: map[string]watcher.Report{}}
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /v1/demo", s.demoJSON)
	mux.HandleFunc("GET /v1/demo.txt", s.demoText)
	mux.HandleFunc("POST /v1/deploys", s.startDeploy)
	mux.HandleFunc("GET /v1/deploys", s.listDeploys)
	mux.HandleFunc("GET /v1/deploys/{id}", s.getDeploy)
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func errJSON(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) authorized(r *http.Request) bool {
	if s.Token == "" {
		return true
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) == 1
}

func (s *Server) startDeploy(w http.ResponseWriter, r *http.Request) {
	if s.Watcher == nil {
		errJSON(w, http.StatusServiceUnavailable, "this instance runs in demo mode; start it with a config file to watch real deploys")
		return
	}
	if !s.authorized(r) {
		errJSON(w, http.StatusUnauthorized, "missing or wrong bearer token")
		return
	}
	var d deploy.Deploy
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		errJSON(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if err := d.Validate(); err != nil {
		errJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.Lock()
	if _, dup := s.reports[d.ID]; dup {
		s.mu.Unlock()
		errJSON(w, http.StatusConflict, "already watching "+d.ID)
		return
	}
	s.reports[d.ID] = watcher.Report{Deploy: d, Verdict: watcher.Watching, Started: time.Now().UTC()}
	s.order = append(s.order, d.ID)
	s.mu.Unlock()

	go func() {
		_, err := s.Watcher.Run(s.ctx, d, func(rep watcher.Report) {
			s.mu.Lock()
			s.reports[d.ID] = rep
			s.mu.Unlock()
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			s.Log.Error("watch failed", "deploy", d.ID, "err", err)
			s.mu.Lock()
			rep := s.reports[d.ID]
			rep.Errors = append(rep.Errors, err.Error())
			s.reports[d.ID] = rep
			s.mu.Unlock()
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"id": d.ID, "status": "watching", "report": "/v1/deploys/" + d.ID})
}

func (s *Server) listDeploys(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	type row struct {
		ID      string          `json:"id"`
		Service string          `json:"service"`
		Version string          `json:"version"`
		Verdict watcher.Verdict `json:"verdict"`
		Issues  int             `json:"open_issues"`
	}
	out := []row{}
	for i := len(s.order) - 1; i >= 0; i-- {
		r := s.reports[s.order[i]]
		n := 0
		for _, is := range r.Issues {
			if is.Priority != "" {
				n++
			}
		}
		out = append(out, row{r.Deploy.ID, r.Deploy.Service, r.Deploy.Version, r.Verdict, n})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getDeploy(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	rep, ok := s.reports[r.PathValue("id")]
	s.mu.RUnlock()
	if !ok {
		errJSON(w, http.StatusNotFound, "no watch with that id")
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) demoJSON(w http.ResponseWriter, r *http.Request) {
	rep, err := demo.Run(r.Context(), io.Discard, false)
	if err != nil {
		errJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) demoText(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	demo.Run(r.Context(), w, false)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	var transcript bytes.Buffer
	rep, err := demo.Run(r.Context(), &transcript, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	issues := rep.Issues
	sort.SliceStable(issues, func(i, j int) bool { return issues[i].Priority != "" && issues[j].Priority == "" })
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page.Execute(w, map[string]any{"Report": rep, "Transcript": transcript.String(), "Live": s.Watcher != nil})
}

var page = template.Must(template.New("index").Funcs(template.FuncMap{
	"lower": strings.ToLower,
	"join":  strings.Join,
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>deploy-watch demo</title>
<style>
:root{color-scheme:light dark;--bg:#0f1115;--fg:#e6e6e6;--mut:#9aa3ad;--card:#171a21;--line:#2a2f3a;--p0:#ff5c5c;--p1:#ffb547;--p2:#5cc8ff;--ok:#4ade80}
@media (prefers-color-scheme:light){:root{--bg:#f7f8fa;--fg:#14161a;--mut:#5b6470;--card:#fff;--line:#e3e6ea}}
body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.55 system-ui,-apple-system,Segoe UI,Roboto,sans-serif}
main{max-width:1040px;margin:0 auto;padding:32px 20px 64px}
h1{font-size:28px;margin:0 0 4px}h2{font-size:18px;margin:32px 0 12px}
p.lead{color:var(--mut);margin:0 0 20px}
.card{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:16px 18px;margin:12px 0}
.verdict{display:flex;gap:12px;align-items:center;flex-wrap:wrap}
.badge{font-weight:700;border-radius:6px;padding:2px 8px;font-size:13px;border:1px solid currentColor}
.P0{color:var(--p0)}.P1{color:var(--p1)}.P2{color:var(--p2)}.none{color:var(--mut)}
table{width:100%;border-collapse:collapse;font-size:14px}th,td{text-align:left;padding:8px 6px;border-bottom:1px solid var(--line);vertical-align:top}
th{color:var(--mut);font-weight:600}
ul{margin:6px 0 0;padding-left:18px;color:var(--mut);font-size:13px}
pre{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:14px;overflow:auto;font-size:12.5px}
code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace}
a{color:var(--p2)}
</style></head><body><main>
<h1>deploy-watch</h1>
<p class="lead">Watches your logs after every deploy, groups errors, tells new from old, sets a P0 to P2 priority and suggests who should own each one.
This page replays a sample deploy with a fast-forwarded clock. <a href="https://github.com/rohitgmehta029-cyber/deploy-watch">Source on GitHub</a> · <a href="/v1/demo">JSON</a> · <a href="/v1/demo.txt">text</a></p>
{{with .Report}}
<div class="card verdict"><strong>{{.Deploy.Service}}</strong> <code>{{.Deploy.PreviousVersion}} → {{.Deploy.Version}}</code> ({{.Deploy.Strategy}})
<span class="badge {{if .Rollback}}P0{{else}}none{{end}}">{{.Verdict}}</span>
{{if .Rollback}}<span>Rollback: {{.Rollback.Action}}</span>{{end}}</div>
<h2>Issues</h2>
<div class="card"><table><tr><th>Priority</th><th>Issue</th><th>Count</th><th>Users</th><th>Suggested owner</th></tr>
{{range .Issues}}<tr><td>{{if .Priority}}<span class="badge {{.Priority}}">{{.Priority}}</span>{{else}}<span class="badge none">none</span>{{end}}<br><small>{{.Status}}</small></td>
<td><code>{{.Title}}</code><ul>{{range .Reasons}}<li>{{.}}</li>{{end}}</ul></td><td>{{.Count}}</td><td>{{.AffectedUsers}}</td>
<td>{{with .Assignment}}<strong>{{.Assignee}}</strong> ({{.Team}}, {{.Confidence}})<ul>{{range .Reasons}}<li>{{.}}</li>{{end}}</ul>{{else}}<small>not ticketed: already happening before the deploy</small>{{end}}</td></tr>
{{end}}</table></div>
{{end}}
<h2>Timeline</h2>
<pre><code>{{.Transcript}}</code></pre>
{{if not .Live}}<p class="lead">This instance runs in demo mode. Run it with a config file to watch your own deploys: see the README.</p>{{end}}
</main></body></html>`))
