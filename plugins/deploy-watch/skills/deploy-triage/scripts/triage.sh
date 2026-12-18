#!/usr/bin/env bash
# Runs `deploywatch triage` for one deploy and prints the JSON report.
# Read-only: it queries logs and git, and installs nothing.
set -euo pipefail

usage() {
  cat >&2 <<'USAGE'
usage: triage.sh --service NAME --at RFC3339 (--loki URL | --logs FILE) [options]
  --commit SHA            new commit (with --previous-commit and --repo: reads changed files)
  --previous-commit SHA
  --repo DIR              local clone for git log, git blame and CODEOWNERS (default: .)
  --version V             label for the new version
  --previous-version V
  --criticality LEVEL     critical, high, normal (default) or low
  --codeowners FILE       CODEOWNERS file, if not in the repo
  --query LOGQL           Loki query template; {{service}} is replaced
  --strip-prefix LIST     comma-separated path prefixes to strip from stack frames
  --baseline DURATION     window before the deploy (default 1h)
  --window DURATION       window after the deploy (default 30m)
USAGE
  exit 2
}

service="" at="" loki="" logs="" commit="" prev_commit="" repo="." version="" prev_version=""
criticality="normal" codeowners="" query="" strip="" baseline="1h" window="30m"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --service) service="$2"; shift 2 ;;
    --at) at="$2"; shift 2 ;;
    --loki) loki="$2"; shift 2 ;;
    --logs) logs="$2"; shift 2 ;;
    --commit) commit="$2"; shift 2 ;;
    --previous-commit) prev_commit="$2"; shift 2 ;;
    --repo) repo="$2"; shift 2 ;;
    --version) version="$2"; shift 2 ;;
    --previous-version) prev_version="$2"; shift 2 ;;
    --criticality) criticality="$2"; shift 2 ;;
    --codeowners) codeowners="$2"; shift 2 ;;
    --query) query="$2"; shift 2 ;;
    --strip-prefix) strip="$2"; shift 2 ;;
    --baseline) baseline="$2"; shift 2 ;;
    --window) window="$2"; shift 2 ;;
    -h|--help) usage ;;
    *) echo "unknown option: $1" >&2; usage ;;
  esac
done
[[ -n "$service" && -n "$at" ]] || usage
[[ -n "$loki" || -n "$logs" ]] || { echo "pass --loki URL or --logs FILE" >&2; exit 2; }

if ! command -v deploywatch >/dev/null 2>&1; then
  cat >&2 <<'MISSING'
deploywatch is not installed. Install it with one of:
  go install github.com/rohitgmehta029-cyber/deploy-watch/cmd/deploywatch@latest
  docker pull ghcr.io/rohitgmehta029-cyber/deploy-watch:latest   (then alias deploywatch='docker run --rm -i ...')
MISSING
  exit 127
fi

json_escape() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }
deploy_json=$(printf '{"service":"%s","at":"%s","version":"%s","previous_version":"%s","commit":"%s","previous_commit":"%s"}' \
  "$(json_escape "$service")" "$(json_escape "$at")" "$(json_escape "${version:-${commit:0:7}}")" \
  "$(json_escape "${prev_version:-${prev_commit:0:7}}")" "$(json_escape "$commit")" "$(json_escape "$prev_commit")")

args=(triage -deploy - -format json -criticality "$criticality" -baseline "$baseline" -window "$window")
if [[ -n "$logs" ]]; then args+=(-logs "$logs"); else args+=(-loki "$loki"); fi
[[ -n "$query" ]] && args+=(-loki-query "$query")
[[ -n "$strip" ]] && args+=(-strip-prefix "$strip")
[[ -n "$codeowners" ]] && args+=(-codeowners "$codeowners")
if [[ -n "$commit" && -n "$prev_commit" ]] && git -C "$repo" rev-parse --git-dir >/dev/null 2>&1; then
  args+=(-git "$repo")
fi

printf '%s' "$deploy_json" | deploywatch "${args[@]}"
