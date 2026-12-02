#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

staticcheck_version=v0.8.2
output=$(mktemp)
trap 'rm -f "$output"' EXIT

fail() {
  echo "CHECK FAILED: $1"
  head -n 30 "$output"
  exit 1
}

run() {
  local step=$1
  shift
  if ! "$@" >"$output" 2>&1; then
    fail "$step"
  fi
}

run gofmt gofmt -l .
if [[ -s "$output" ]]; then
  fail gofmt
fi
run build go build ./...
run vet go vet ./...
staticcheck=$(command -v staticcheck || true)
if [[ -z "$staticcheck" ]]; then
  for dir in "$(go env GOBIN)" "$(go env GOPATH)/bin" "$HOME/.local/bin"; do
    if [[ -n "$dir" && -x "$dir/staticcheck" ]]; then
      staticcheck=$dir/staticcheck
      break
    fi
  done
fi
if [[ -n "$staticcheck" ]]; then
  run staticcheck "$staticcheck" -checks 'SA*,-SA1019' ./...
else
  echo "Install staticcheck: go install honnef.co/go/tools/cmd/staticcheck@${staticcheck_version}"
  echo "SKIPPED staticcheck"
fi
run lint go run ./e2e/lint
# A lasting timer lives in internal/schedule. ticker_polls end with their command, call or connection.
ticker_polls=(
  internal/cli/node/node_top.go internal/owner/flow.go internal/owner/ask.go internal/repair/stop_unix.go
  internal/node/start_windows.go internal/node/service_start_darwin.go
  internal/node/upgrade.go internal/node/resume_handover.go internal/node/node.go internal/client/stream.go
  internal/proc/proc_unix.go internal/proc/proc_windows.go internal/session/project_git.go
  internal/page/feed.go internal/page/ws.go
  internal/cli/nodeupgrade/node_swap.go internal/session/slots.go
)
: >"$output"
while IFS=: read -r file line _; do
  listed=0
  for f in "${ticker_polls[@]}"; do
    [[ "$f" == "$file" ]] && listed=1
  done
  if [[ $listed -eq 0 ]]; then
    echo "$file:$line: a lasting ticker belongs in internal/schedule; a ticker that ends with its command goes in ticker_polls" >>"$output"
  fi
done < <(grep -rnE 'time\.(NewTicker|Tick)\(' --include='*.go' --exclude='*_test.go' internal cmd | grep -v "^internal/schedule/" || true)
if [[ -s "$output" ]]; then
  fail tickers
fi


if [[ -n "$staticcheck" ]]; then
  echo "CHECK OK"
else
  echo "CHECK OK (staticcheck SKIPPED)"
fi
