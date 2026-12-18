---
name: deploy-triage
description: Check whether a deploy broke anything. Use when the user asks if a release, deploy or rollout caused errors, wants the errors since a deploy grouped and ranked, or asks who should look at a production error after a deploy. Runs deploy-watch against Loki or a log file plus the local git repo, then explains each new or worse error with its priority, the suspect commit and a suggested owner.
---

# Deploy triage with deploy-watch

deploy-watch compares the error logs after a deploy with the hour before it. It groups
log lines by a normalized stack-trace fingerprint, marks each group **new**, **regressed**
or **existing**, gives new and regressed groups a P0, P1 or P2 priority, and suggests an
owner from the files the deploy changed, CODEOWNERS and git blame.

## 1. Gather what you need

Ask only for what you can't find yourself.

| Needed | Where to look first |
|---|---|
| Service name | The repo name, the deploy manifest, or the `service` label in Loki |
| Deploy time | The CI/CD run, a git tag date (`git log -1 --format=%cI <tag>`), or ask |
| New and previous commit | `git describe`, release tags, or the deploy log |
| Logs | `LOKI_URL` (plus `LOKI_USERNAME`/`LOKI_PASSWORD` for Grafana Cloud), or a JSON-lines file |
| Criticality | Ask once: critical, high, normal or low. Default `normal`. |

Logs must cover at least an hour before the deploy, so the baseline is meaningful.

## 2. Run the triage

Use the helper script; it installs nothing and only reads.

```bash
bash "${CLAUDE_PLUGIN_ROOT}/skills/deploy-triage/scripts/triage.sh" \
  --service orders-api --at 2026-12-18T14:30:00Z \
  --commit "$(git rev-parse HEAD)" --previous-commit "$(git rev-parse v2.13.4)" \
  --repo . --criticality critical \
  --loki "$LOKI_URL"            # or: --logs ./app.jsonl
```

Useful extras: `--version`/`--previous-version` for labels, `--strip-prefix /app/` when stack
frames carry a container path, `--window 30m` and `--baseline 1h` to change the windows,
`--query '{app="{{service}}"} |= "error"'` when the Loki labels differ.

If `deploywatch` is not on the PATH, the script tells you how to get it. Show that to the
user and let them install it; don't install it yourself.

The script prints JSON (the full report). Read it; don't paste it back.

## 3. Explain the result

Lead with the verdict: `healthy`, `degraded` or `rollback_recommended`.

Then, for each issue with a priority, P0 first, one short paragraph:

- what fails (the issue title) and how often (`count`, `rate_per_min`, `affected_users`)
- whether the deploy caused it: `new` means it never appeared in the baseline; `regressed`
  means it existed but is now at least `regression_factor` times more frequent
- the suggested owner and why, from `assignment.reasons` (for example "changed
  internal/pricing/discount.go in 7c41d09, which is in the stack trace"), and the confidence
- where to look first: `assignment.suspect_file` and `assignment.suspect_commit`

Mention `existing` issues only as a count: they were already happening before the deploy.
If `rollback` is present, say what it recommends and that it was not carried out.

## 4. Offer next steps, and wait for a yes

Good follow-ups, each on the user's word:

- open the suspect file at the top in-app frame and read the diff:
  `git show <suspect_commit> -- <suspect_file>`
- draft a ticket body for the owner from the issue (don't file it)
- write a failing test that reproduces the stack trace

Never roll back, page someone, or open tickets in a real tracker from this skill. Those
belong to the user or to a deploy-watch server they configured.

## Notes

- Without git history, ownership falls back to CODEOWNERS and the service's team, with
  `low` confidence. Say so.
- An empty result usually means the log query matched nothing: check the service label and
  that the time range includes the deploy.
