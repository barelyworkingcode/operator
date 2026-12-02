#!/usr/bin/env bash
set -euo pipefail

fail() {
  printf 'FAIL %s\n' "$1"
  exit 1
}

if [[ $# -lt 2 || ! $1 =~ ^[^/]+/[^/]+$ ]]; then
  fail 'usage: scripts/check-peer-container.sh <node>/<project> <VAR>...'
fi
project=$1
node=${project%%/*}
shift
for variable in "$@"; do
  [[ $variable =~ ^[a-zA-Z_][a-zA-Z0-9_]*$ ]] || fail 'invalid variable name'
done
command -v jq >/dev/null || fail 'jq is required'

target=
cleanup() {
  if [[ -n $target ]]; then
    op kill "$target" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT
trap 'exit 1' INT TERM

launch=$(op project launch "$project" --name "check-$$" --json -- "hi") || fail launch
target=$(jq -er '.target | strings | select(test("^[^/]+/[^/]+$"))' <<< "$launch" 2>/dev/null) || fail 'launch target'
host=${target%%/*}
session=${target#*/}
[[ $host != "$node" ]] || fail 'worker host'
printf 'Worker host %s\n' "$host"

op wait "$target" >/dev/null 2>&1 || fail wait
printf 'Session settled\n'
op ps "$host" --json 2>/dev/null |
  jq -e --arg host "$host" --arg session "$session" --arg node "$node" \
    'any(.sessions[]; .name == $session and .container.name == $host and .container.node == $node
      and (.container.image | strings | length > 0))' >/dev/null 2>&1 || fail 'container session'
printf 'Container session listed\n'

logs=$(op logs "$target" --event session.secret --json 2>/dev/null) || fail 'secret events'
for variable in "$@"; do
  jq -e --arg binding " in $variable" \
    'any(.lines[]; .msg | endswith($binding))' <<< "$logs" >/dev/null 2>&1 || fail "binding $variable"
  printf 'Binding %s\n' "$variable"
done
transcript=$(op peek "$target" 2>/dev/null) || fail peek
[[ $transcript != *'Not logged in'* ]] || fail login
printf 'Login checked\n'

op kill "$target" >/dev/null 2>&1 || fail 'stop session'
target=
printf 'Session stopped\nPASS\n'
