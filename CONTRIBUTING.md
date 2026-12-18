# Contributing to deploy-watch

Thanks for helping. Bug reports, new adapters and docs fixes are all welcome.

## Getting started

```bash
git clone https://github.com/rohitgmehta029-cyber/deploy-watch
cd deploy-watch
make test        # go test -race ./...
make simulate    # replays the sample deploy, no accounts needed
make compose-up  # Loki, Grafana, deploy-watch and a log generator
```

You need Go 1.25 or newer. Docker is only needed for the compose stack.

## Where things live

| Folder | What it does |
|---|---|
| `internal/logs` | Log sources: Loki, JSON-lines files |
| `internal/fingerprint` | Turns a message and stack trace into a stable group id |
| `internal/triage` | Baseline comparison and the P0 to P2 policy |
| `internal/owners` | CODEOWNERS, git blame, on-call schedules, the people directory |
| `internal/deploy` | Deploy events and changed files (GitHub compare API, local git) |
| `internal/sink` | Where tickets go: GitHub Issues, Jira, Slack, webhooks |
| `internal/rollback` | Rollback advice and the optional rollback hook |
| `internal/watcher` | The watch loop that ties it together |
| `plugins/deploy-watch` | The Claude Code plugin and its `deploy-triage` skill |

## Adding an adapter

Each integration is a small interface, so a new one is usually one file plus a test:

- a log source implements `logs.Source`
- a ticket tracker or chat tool implements `sink.Sink`
- an on-call provider implements `owners.OnCall`
- a change source implements `deploy.ChangeSource`

Wire it into `internal/config`, add it to `deploy-watch.example.yaml`, and test it against
`httptest.Server` rather than the real service. Tests must not need network access or accounts.

## Pull requests

- Keep each PR to one change, with a test that fails without it.
- Run `make lint test` before pushing.
- Describe the behaviour before and after in the PR description.

By contributing you agree that your work is released under the MIT license.
