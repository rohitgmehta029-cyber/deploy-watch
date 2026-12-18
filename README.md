# deploy-watch

[![CI](https://github.com/rohitgmehta029-cyber/deploy-watch/actions/workflows/ci.yml/badge.svg)](https://github.com/rohitgmehta029-cyber/deploy-watch/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/go-1.25%2B-00ADD8?logo=go)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-green.svg)](LICENSE)
[![Live demo](https://img.shields.io/badge/demo-live-46E3B7?logo=render)](https://deploy-watch.onrender.com)
[![Claude Code plugin](https://img.shields.io/badge/Claude%20Code-plugin-D97757)](#claude-code-plugin)

**After every deploy, deploy-watch reads your logs, finds the errors that deploy introduced,
ranks them P0 to P2 and tells you who should look at each one.**

A thousand log lines become one issue. Errors that were already there before the deploy are
left alone. New ones get a priority, a suspect commit and an owner, and land in GitHub Issues,
Jira or Slack. For critical services it can recommend (or trigger) a rollback.

**[Live demo](https://deploy-watch.onrender.com)** · [Quick start](#quick-start) · [How it decides](#how-it-decides) · [Configuration](deploy-watch.example.yaml)

![deploywatch simulate replaying a bad deploy](docs/demo.gif)

## What it does

- **Watches logs after a deploy** from Grafana Loki (self-hosted or Grafana Cloud) or JSON-lines files.
- **Groups errors by fingerprint**: the message with ids, numbers, emails and IPs normalized,
  plus the top in-app stack frames (Go, Python, Java and Node traces).
- **Compares with a baseline** from before the deploy, so each group is `new`, `regressed`
  (much more frequent than before) or `existing` (not the deploy's fault, not ticketed).
- **Sets a priority** from error rate, users affected and how critical the service is.
- **Suggests an owner**: the author of a changed file that appears in the stack trace,
  else git blame on the top frame, mapped to a team through CODEOWNERS, then cross-checked
  with the on-call rotation (YAML schedule or PagerDuty).
- **Opens one ticket per issue** in GitHub Issues, Jira, Slack or any webhook, and updates it
  if the priority goes up. An optional AI summary can head each ticket.
- **Advises on rollback** for critical services, aware of blue-green, canary and rolling deploys.
  In `auto` mode it calls your rollback hook; by default it only recommends.

Everything is pluggable and every adapter has a mock, so the whole thing runs without accounts.

## Quick start

### 1. See it work in ten seconds

```bash
go install github.com/rohitgmehta029-cyber/deploy-watch/cmd/deploywatch@latest
deploywatch simulate
```

### 2. Triage a log file offline

```bash
deploywatch simulate -export ./sample          # writes app.jsonl, deploy.json, CODEOWNERS
deploywatch triage -logs ./sample/app.jsonl -deploy ./sample/deploy.json \
  -codeowners ./sample/CODEOWNERS -criticality critical
```

Point `-logs` at your own JSON-lines file (`time`, `level`, `msg`, `stack`, `user_id`), or
use `-loki $LOKI_URL` and `-git .` to read Loki and your local repo directly.

### 3. Run the full stack locally

```bash
docker compose up --build
```

This starts Loki, Grafana, deploy-watch and a generator that backfills an hour of normal
errors, then ships a bad release 90 seconds later. Open Grafana at
[localhost:3000](http://localhost:3000) and follow the tickets with
`docker compose logs -f deploywatch`.

## Use it in your pipeline

**As a CD step** that blocks a promotion when the new version is unhealthy:

```bash
deploywatch watch -config deploy-watch.yaml -deploy deploy.json -fail-on P0   # exits 3 on a P0
```

**As a service** that your deploy tool notifies:

```bash
curl -X POST https://deploy-watch.internal/v1/deploys \
  -H "Authorization: Bearer $DW_API_TOKEN" \
  -d '{"service":"orders-api","version":"v2.14.0","previous_version":"v2.13.4",
       "commit":"3f9a2c1","previous_commit":"b81d77e","repo":"acme/shop","strategy":"blue-green"}'
```

`GET /v1/deploys/{id}` returns the live report. Install the service with Docker or Helm:

```bash
docker run -p 8080:8080 -v $PWD/deploy-watch.yaml:/etc/dw.yaml \
  ghcr.io/rohitgmehta029-cyber/deploy-watch serve -config /etc/dw.yaml

helm install deploy-watch ./charts/deploy-watch \
  --set-file config=deploy-watch.yaml --set-file codeowners=.github/CODEOWNERS \
  --set existingSecret=deploy-watch-secrets
```

Start from [`deploy-watch.example.yaml`](deploy-watch.example.yaml). Secrets are read from
`${ENV_VARS}`, so the file can live in git.

## How it decides

```mermaid
flowchart LR
  CD[Deploy event<br/>CI/CD, API or CLI] --> W[Watcher]
  L[(Loki / log files)] -->|baseline + live window| W
  W --> F[Fingerprint<br/>normalize message + stack]
  F --> T{Baseline<br/>compare}
  T -->|existing| X[ignored]
  T -->|new / regressed| P[Priority policy<br/>P0 · P1 · P2]
  G[(Git: changed files,<br/>blame)] --> O[Ownership]
  CO[(CODEOWNERS)] --> O
  OC[(On-call<br/>schedule / PagerDuty)] --> O
  P --> O
  O --> S[Ticket sinks<br/>GitHub · Jira · Slack · webhook]
  P --> R[Rollback advice<br/>blue-green / canary / rolling]
  R -.auto mode.-> H[Rollback hook]
```

**Priority** (all thresholds are configurable):

| Situation | Priority |
|---|---|
| A new crash (panic, fatal) on a critical service | P0 |
| 20+ errors a minute or 50+ users, on a critical or high service | P0 |
| The same, on a normal service | P1 |
| 5+ errors a minute or 10+ users | P1 |
| Anything else new or regressed | P2 |
| Low-criticality services | never above P2 |
| Regressed (existed before, now 3x worse) | at most P1 |

**Ownership**, strongest signal first:

1. A file in the stack trace **changed in this deploy**: its author, high confidence.
2. Otherwise **git blame** on the top in-app frame: medium confidence.
3. **CODEOWNERS** maps the file to a team; the team's **on-call** person is the assignee when
   confidence isn't high.
4. The service's default team, low confidence.

Every ticket lists the reasons, so a wrong guess is easy to spot and fix.

## Claude Code plugin

The repo is also a Claude Code plugin marketplace with a `deploy-triage` skill. Ask Claude
"did the 14:30 deploy of orders-api break anything?" and it runs the triage against your Loki
and local repo, then walks you through each issue, the suspect commit and the owner.

```
/plugin marketplace add rohitgmehta029-cyber/deploy-watch
/plugin install deploy-watch@deploy-watch
```

It only reads. It never rolls back, pages anyone or files tickets on its own.
See [`plugins/deploy-watch/skills/deploy-triage/SKILL.md`](plugins/deploy-watch/skills/deploy-triage/SKILL.md).

## AI summaries (optional)

Set `summary.provider: claude` with a `model` and `ANTHROPIC_API_KEY`, and each ticket opens
with two or three sentences on what fails, how likely the deploy caused it and where to look.
Only the facts deploy-watch collected are sent. If the call fails, the ticket falls back to the
built-in template summary.

## Project layout

```
cmd/deploywatch     CLI: serve, watch, triage, simulate
cmd/loggen          replays the sample deploy into Loki (docker compose)
internal/           logs, fingerprint, triage, owners, deploy, sink, rollback, summary, watcher, server
charts/deploy-watch Helm chart
plugins/            Claude Code plugin and skill
deploy/             Loki and Grafana config for the local stack
```

## Development

```bash
make test       # unit and end-to-end tests, race detector on
make lint
make simulate
```

Contributions are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md). New log sources, ticket
trackers and on-call tools are each one small interface.

## Roadmap

Help is very welcome on any of these. Issues marked
[good first issue](https://github.com/rohitgmehta029-cyber/deploy-watch/labels/good%20first%20issue)
are small and well scoped.

- **More log sources**: Elasticsearch / OpenSearch, CloudWatch Logs, Datadog Logs
- **More ticket sinks**: Linear, PagerDuty incidents, Microsoft Teams, Opsgenie
- **On-call**: Opsgenie and Grafana OnCall schedules
- **Persistence**: keep watches in SQLite or Postgres so restarts don't lose them
- **Deploy sources**: listen for Argo CD, Argo Rollouts and GitHub Deployments events
- **Grafana annotations**: mark the deploy and each new issue on your dashboards
- **Prometheus metrics**: `/metrics` with watches, issues by priority and sink errors
- **Better grouping**: more languages' stack traces (.NET, Ruby, Rust) and configurable normalizers

## Limits

- Watches are kept in memory; run a single replica, and a restart forgets running watches.
- Ownership is only as good as your CODEOWNERS and commit emails. The people directory maps
  emails and GitHub handles to Slack and Jira ids.
- Auto-fix is out of scope on purpose. deploy-watch points at the code; people change it.

## License

[MIT](LICENSE)
