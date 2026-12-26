#!/usr/bin/env bash
# A throwaway op dev node with the page, for the native app: built from this worktree, in a scratch HOME,
# on loopnet, with stand-in sessions. Never touches ~/.op or a live node.
#
#   devnode.sh up [--listen <addr:port>] [--host <name>] [--demo|--e2e]   start it (demo sessions with --demo; a topic, worker and post for the UI e2e tests with --e2e)
#   devnode.sh link [--host <name>]                                print the key link (sign-in URL)
#   devnode.sh restart                                             restart the node: same state and key link; chats resumed, a new terminal
#   devnode.sh down                                                stop it and remove its state
#
# --listen also serves the page on that address (op node up --page-listen), for other machines on the LAN.
# --host is the name those machines use for this one; the link is printed with it.
# OP_DEVNODE_DIR picks the state folder (default /tmp/op-native-devnode).
set -euo pipefail

dir=${OP_DEVNODE_DIR:-/tmp/op-native-devnode}
repo=$(cd "$(dirname "$0")/../../.." && pwd)
home=$dir/home
bin=$dir/bin

case "$home" in "$HOME"|"$HOME"/.op*) echo "devnode: refusing the account's own HOME" >&2; exit 2 ;; esac

opx() {
  env -i HOME="$home" PATH="$bin:/usr/local/bin:/usr/bin:/bin" OP_USAGE_POLL=off OP_TEST_INPLACE=1 \
    STANDIN_OP="$bin/op" TERM=xterm-256color LANG=C.UTF-8 op "$@"
}

link() {
  local host=$1 url
  url=$(opx page link --json | sed -n 's/.*"url":"\([^"]*\)".*/\1/p')
  if [ -n "$host" ] && [ -n "$listen" ]; then
    url=$(printf '%s' "$url" | sed "s#^http://[^/]*#http://$host:${listen##*:}#")
  fi
  printf '%s\n' "$url"
}

wait_state() { # session state
  for _ in $(seq 1 100); do
    opx ps --json | grep -q "\"name\":\"$1\",[^}]*\"state\":\"$2\"" && return 0
    sleep 0.1
  done
  echo "devnode: $1 did not reach $2" >&2
  return 1
}

cmd=${1:-}; shift || true
listen="" host="" demo=0 e2e=0
while [ $# -gt 0 ]; do
  case $1 in
    --listen) listen=$2; shift 2 ;;
    --host) host=$2; shift 2 ;;
    --demo) demo=1; shift ;;
    --e2e) e2e=1; shift ;;
    *) echo "devnode: unknown flag $1" >&2; exit 2 ;;
  esac
done
[ -f "$dir/listen" ] && [ -z "$listen" ] && listen=$(cat "$dir/listen")

case $cmd in
up)
  mkdir -p "$bin" "$home/.op" "$dir/work"
  (cd "$repo" && go build -o "$bin/op" ./cmd/op && go build -o "$bin/claude" ./e2e/standin)
  printf '%s\n' '{"hosts":[{"name":"local","kind":"local","isolation":{"minimum":"host"}}]}' >"$home/.op/hosts.json"
  up=(node up --page)
  [ -n "$listen" ] && up+=(--page-listen "$listen") && printf '%s' "$listen" >"$dir/listen"
  opx "${up[@]}" >/dev/null
  opx node join --loop "$dir/net" --name devnode >/dev/null
  opx tool add local claude --adapter claude --path "$bin/claude" >/dev/null
  mkdir -p "$home/chief"
  opx chief set --dir "$home/chief" --tool claude >/dev/null
  opx start local claude --dir "$dir/work" --name chat1 >/dev/null
  opx tool add local sterm --adapter terminal --path "$bin/claude" --arg term >/dev/null
  opx start local sterm --dir "$dir/work" --name term1 >/dev/null
  opx start local claude --dir "$dir/work" --name tui1 --terminal >/dev/null
  wait_state chat1 idle
  # media1: a picture from the owner, then two tool calls (one ok, one failed) with their results, for the
  # transcript's thumbnails, viewer and tool-call expand. base64 -d: GNU, and macOS 13 on.
  opx start local claude --dir "$dir/work" --name media1 >/dev/null
  printf '%s' 'iVBORw0KGgoAAAANSUhEUgAAAGAAAABAAgMAAACYWpqdAAAADFBMVEUcHB7/nwoKhP/y8vcyBPUfAAAAT0lEQVR4nGL4jwMMNYnhA0KhgIFhFRyiSaxggkE0iQVcMIgm0aAFg2gScCtWoUnArViBJgG3YgGaBNyKBjQJVCuQJEb9MeqPEeuPYQEBAwCeYq5g910dvwAAAABJRU5ErkJggg==' | base64 -d >"$dir/work/layout.png"
  asst() { printf '{"type":"assistant","message":{"role":"assistant","content":[%s]}}\n' "$1"; }
  result() { printf '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"%s","content":"%s","is_error":%s}]}}\n' "$1" "$2" "$3"; }
  {
    asst '{"type":"text","text":"Checking the work folder first."}'
    asst '{"type":"tool_use","id":"tu-media-1","name":"Bash","input":{"command":"ls -l"}}'
    result tu-media-1 'total 8\n-rw-r--r--  1 dev  dev  295 layout.png\ndrwxr-xr-x  2 dev  dev   64 src' false
    asst '{"type":"tool_use","id":"tu-media-2","name":"Read","input":{"file_path":"src/missing.swift"}}'
    result tu-media-2 'File does not exist: src/missing.swift' true
    asst '{"type":"text","text":"The layout has two panes; src/missing.swift is not there yet."}'
  } >"$dir/media.journal"
  wait_state media1 idle
  opx send media1 "Here is the layout sketch." --image "$dir/work/layout.png" >/dev/null
  opx wait media1 --timeout 30s >/dev/null
  opx send media1 "standin journal $dir/media.journal" >/dev/null
  opx wait media1 --timeout 30s >/dev/null
  if [ "$demo" = 1 ]; then
    opx start local claude --dir "$dir/work" --name build-watch >/dev/null
    opx start local claude --dir "$dir/work" --name pm-login >/dev/null
    wait_state build-watch idle
    opx send build-watch "standin lines 12" >/dev/null
    wait_state pm-login idle
    opx send pm-login "standin ask Which branch should the login form land on? Recommendation: main, behind the flag." >/dev/null
    wait_state pm-login needs-you
    opx send chat1 "Summarise the last build, please." >/dev/null
  fi
  if [ "$e2e" = 1 ]; then
    # A topic with its stand-in lead, a worker w1 bound to it whose journal makes a transcript longer than one
    # page (200 entries), and a lead-less post.
    printf 'E2E sign-in copy\n\nCheck the sign-in copy on the login form.\n' >"$dir/e2e.brief"
    topic=$(opx topic new "E2E sign-in copy" --brief "$dir/e2e.brief" --json)
    tid=$(printf '%s' "$topic" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
    lead=$(printf '%s' "$topic" | sed -n 's/.*"lead":"\([^"]*\)".*/\1/p')
    wait_state "$lead" idle
    opx start local claude --dir "$dir/work" --name w1 --topic "$tid" >/dev/null
    wait_state w1 idle
    {
      for i in $(seq 1 200); do
        asst "{\"type\":\"tool_use\",\"id\":\"tu-e2e-$i\",\"name\":\"Bash\",\"input\":{\"command\":\"ls step $i\"}}"
        result "tu-e2e-$i" "ok $i" false
      done
      asst '{"type":"text","text":"w1 checked the sign-in copy."}'
    } >"$dir/e2e.journal"
    opx send w1 "standin journal $dir/e2e.journal" >/dev/null
    opx wait w1 --timeout 60s >/dev/null
    printf 'E2E briefing\n\nSign-in copy: one decision waits on you.\n\nQuotas: fine.\n' >"$dir/e2e.post"
    opx topic new "E2E briefing" --post "$dir/e2e.post" >/dev/null
  fi
  echo "page: $(link "$host")"
  ;;
link)
  link "$host"
  ;;
restart)
  # op node restart, not down and up: the state folder and the key link stay, so an app sees the page drop and come
  # back. A restart ends every session (exited (restart)); the chats are resumed, and a terminal, which cannot be
  # resumed, is started anew as term2, term3, .... Reattaching to a terminal that lives on needs a network drop.
  [ -d "$home/.op" ] || { echo "devnode: no node in $dir" >&2; exit 1; }
  opx node restart --force >/dev/null
  for s in chat1 media1 tui1 build-watch pm-login; do opx resume "$s" >/dev/null 2>&1 || true; done
  n=$(( $(cat "$dir/restarts" 2>/dev/null || echo 1) + 1 ))
  printf '%s' "$n" >"$dir/restarts"
  opx start local sterm --dir "$dir/work" --name "term$n" >/dev/null
  echo "page: $(link "$host")"
  echo "terminal: local/term$n (term1 and older ended with the restart)"
  ;;
down)
  opx node down >/dev/null 2>&1 || true
  rm -rf "$dir"
  ;;
*)
  sed -n '2,13p' "$0" >&2
  exit 2
  ;;
esac
