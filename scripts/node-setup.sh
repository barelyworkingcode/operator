#!/bin/sh
# Set up an op node on this machine, from the op binary you copied here: copy it to ~/.op/bin/op, write its
# login service (systemd user unit on Linux, LaunchAgent op.node on macOS), run the node from the copy, join
# the tailnet, and say what to run on the chief. Linux and macOS. The repo is not needed.
set -u

usage() {
  cat <<'USAGE'
Usage: node-setup.sh [--op <path>] [--name <name>] [--key-stdin] [--no-join] [-h|--help]

  --op <path>            the op binary to install; default ./op beside this script
  --name <name>          the node's name on the tailnet (device op-<name>); default this machine's short host name
  --key-stdin            read a tailnet auth key, one line, from stdin; no key is ever an argument
  --no-join              stop after the install and the node restart: no join
USAGE
}

here=$(cd "$(dirname "$0")" && pwd)
op_src="$here/op"
name=""
key=0
no_join=0
while [ $# -gt 0 ]; do
  case "$1" in
    --op) [ $# -ge 2 ] || { echo "node-setup: --op needs a path" >&2; exit 2; }; op_src=$2; shift 2 ;;
    --name) [ $# -ge 2 ] || { echo "node-setup: --name needs a name" >&2; exit 2; }; name=$2; shift 2 ;;
    --key-stdin) key=1; shift ;;
    --no-join) no_join=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "node-setup: unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[ -f "$op_src" ] || { echo "node-setup: no op binary at $op_src; pass --op <path>" >&2; exit 2; }
chmod +x "$op_src" 2>/dev/null || true

# install_op copies op to ~/.op/bin/op, writes the login service and runs the node from the copy. The
# service text equals internal/node/service_render.go: the node ends with exit 75 after an upgrade and the
# service manager starts it again. OP_SERVICE_DIR and OP_SERVICE_CTL are the
# test seams of internal/node/boot.go, set together or not at all.
state="$HOME/.op"
copy="$state/bin/op"
svc_dir=${OP_SERVICE_DIR:-}
svc_ctl=${OP_SERVICE_CTL:-}

fail() { echo "node-setup: $1" >&2; exit "${2:-1}"; }

# svc runs a service tool, or the seam program in its place with the tool name first.
svc() {
  if [ -n "$svc_ctl" ]; then "$svc_ctl" "$@"; else "$@"; fi
}

# The service text is written to a temp file by the main shell, every step checked: a pipe into a function
# would run it in a subshell, where a failure could not stop the script.
# begin_write <file> makes the folder and sets tmp; finish_write <file> <mode> moves tmp into place unless the bytes are the same.
begin_write() {
  mkdir -p "$(dirname "$1")" || fail "make $(dirname "$1") writable for $user"
  tmp="$1.tmp.$$"
}

finish_write() {
  if [ -f "$1" ] && cmp -s "$tmp" "$1"; then rm -f "$tmp"; return 0; fi
  chmod "$2" "$tmp" && mv -f "$tmp" "$1" || { rm -f "$tmp"; fail "write $1"; }
}

# stamp_version prints the version a build was stamped with, read from its bytes, so it works for a build for
# another OS; an unstamped build is dev (internal/install BuiltVersion).
stamp_version() {
  v=$(grep -a -o "opstamp\[[^]]*\]" "$1" 2>/dev/null | head -1 | sed -e "s/^opstamp\[//" -e "s/\]\$//")
  printf "%s" "${v:-dev}"
}

# place_linux_ops copies each op-linux-<arch> beside the source build into ~/.op/bin, so container workers
# start with no copy by hand. A file already identical, or a source folder equal to the install folder, is
# left alone and not listed; a file stamped with another version than the installed op is skipped and named.
place_linux_ops() {
  placed=""; skipped=""
  src_dir=$(cd -P "$(dirname "$op_src")" && pwd -P) || return 0
  bin_dir=$(cd -P "$state/bin" && pwd -P) || return 0
  [ "$src_dir" != "$bin_dir" ] || return 0
  for f in "$src_dir"/op-linux-*; do
    [ -f "$f" ] || continue
    arch=${f##*/op-linux-}
    case "$arch" in ""|*[!a-z0-9]*) continue ;; esac
    got=$(stamp_version "$f")
    if [ "$got" != "$version" ]; then
      skipped="$skipped${skipped:+; }$f is version $got and the installed op is $version"
      continue
    fi
    dst="$bin_dir/op-linux-$arch"
    if [ -f "$dst" ] && cmp -s "$f" "$dst"; then continue; fi
    if cp "$f" "$dst.new" && chmod 755 "$dst.new" && mv -f "$dst.new" "$dst"; then
      placed="$placed${placed:+, }$arch"
    else
      rm -f "$dst.new"
      skipped="$skipped${skipped:+; }$dst: copy failed"
    fi
  done
}

xml() { sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' -e 's/"/\&#34;/g' -e "s/'/\&#39;/g"; }

json_field() { sed -n "s/.*\"$2\":\"\{0,1\}\([^\",}]*\).*/\1/p" "$1" | head -1; }

install_op() {
  if { [ -n "$svc_dir" ] && [ -z "$svc_ctl" ]; } || { [ -z "$svc_dir" ] && [ -n "$svc_ctl" ]; }; then
    fail "OP_SERVICE_DIR and OP_SERVICE_CTL are set together or not at all" 2
  fi
  os=$(uname -s)
  case "$os" in Linux|Darwin) ;; *) fail "op node setup runs on macOS and Linux; on Windows run scripts/node-setup.ps1" 2 ;; esac
  user=$(id -un)
  if [ "$os" = Linux ] && [ -z "$svc_ctl" ] && [ ! -d /run/systemd/system ]; then
    fail "no systemd user manager on this host; start the node by hand after a reboot: op node up"
  fi

  mkdir -p "$state/bin" || fail "make $state/bin writable for $user"
  cp "$op_src" "$copy.tmp" && chmod 755 "$copy.tmp" && mv -f "$copy.tmp" "$copy" || fail "copy $op_src to $copy"
  version=$("$copy" version --json | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')
  [ -n "$version" ] || fail "the copy at $copy does not run on this machine"

  if [ "$os" = Linux ]; then
    dir=${svc_dir:-$HOME/.config/systemd/user}
    unit="$dir/op-node.service"
    q=$(printf '%s' "$copy" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/%/%%/g' -e 's/\$/$$/g')
    begin_write "$unit"
    printf '[Unit]\nDescription=op node\n[Service]\nType=notify\nNotifyAccess=all\nRestart=on-failure\nRestartForceExitStatus=75\nRestartSec=5\nMemoryHigh=85%%\nExecStart="%s" node up --foreground --service\n[Install]\nWantedBy=default.target\n' "$q" > "$tmp" || fail "write $unit"
    finish_write "$unit" 644
    mkdir -p "$dir/default.target.wants" && ln -sfn "$unit" "$dir/default.target.wants/op-node.service" || fail "write $dir/default.target.wants/op-node.service"
    if [ -n "$svc_ctl" ] || [ ! -e "/var/lib/systemd/linger/$user" ]; then
      svc loginctl enable-linger "$user" || fail "enable linger for $user; run on the host: sudo loginctl enable-linger $user"
    fi
    mechanism=systemd-user; service_file=$unit
  else
    dir=${svc_dir:-$HOME/Library/LaunchAgents}
    plist="$dir/op.node.plist"
    begin_write "$plist"
    {
      printf '<?xml version="1.0" encoding="UTF-8"?>\n'
      printf '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">\n'
      printf '<plist version="1.0">\n<dict>\n\t<key>Label</key>\n\t<string>op.node</string>\n\t<key>ProgramArguments</key>\n\t<array>\n'
      for a in "$copy" node up --foreground --service; do printf '\t\t<string>%s</string>\n' "$(printf '%s' "$a" | xml)"; done
      printf '\t</array>\n'
      printf '\t<key>WorkingDirectory</key>\n\t<string>%s</string>\n' "$(printf '%s' "$state" | xml)"
      printf '\t<key>StandardErrorPath</key>\n\t<string>%s</string>\n' "$(printf '%s' "$state/node/err.log" | xml)"
      if [ -n "${PATH:-}" ]; then
        printf '\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>PATH</key>\n\t\t<string>%s</string>\n\t</dict>\n' "$(printf '%s' "$PATH" | xml)"
      fi
      printf '\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n</dict>\n</plist>\n'
    } > "$tmp" || fail "write $plist"
    finish_write "$plist" 644
    mechanism=launchd; service_file=$plist
  fi

  place_linux_ops
  echo "installed op $version at $copy"
  echo "service: $mechanism $service_file"
  [ -z "$placed" ] || echo "linux ops: $placed"
  [ -z "$skipped" ] || echo "linux ops not placed: $skipped"

  # Restart the node on the copy.
  node_json="$state/node/node.json"
  if [ -f "$node_json" ]; then
    old_pid=$(json_field "$node_json" pid)
    if [ -n "$old_pid" ] && kill -0 "$old_pid" 2>/dev/null; then
      "$copy" node down || exit $?
    fi
  fi
  if [ "$os" = Linux ]; then
    svc systemctl --user daemon-reload || fail "reload the systemd user manager"
    svc systemctl --user start op-node.service || fail "start op-node.service; read $state/node/err.log; run: systemctl --user status op-node"
  else
    target="gui/$(id -u)/op.node"
    if svc launchctl print "$target" >/dev/null 2>&1; then
      svc launchctl bootout "$target" || fail "unload op.node: launchctl bootout $target"
    fi
    mkdir -p "$state/node"
    svc launchctl bootstrap "gui/$(id -u)" "$plist" || fail "load $plist; read $state/node/err.log; run: launchctl print $target"
  fi
  # Neither systemctl start nor launchd gives a ready line the script reads, so poll on both.
  # os.Executable resolves symlinks, so compare against the resolved copy.
  real_copy=$(cd -P "$state/bin" && pwd -P)/op
  tries=0
  while :; do
    pid=$(json_field "$node_json" pid 2>/dev/null)
    exe=$(sed -n 's/.*"exe":"\([^"]*\)".*/\1/p' "$node_json" 2>/dev/null | head -1)
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null && [ "$exe" = "$real_copy" ]; then break; fi
    tries=$((tries + 1))
    [ "$tries" -le 300 ] || fail "the node did not run from $copy within 30s; read $state/node/err.log"
    sleep 0.1
  done
  echo "node running from $copy, pid $pid"
}

install_op
[ "$no_join" -eq 0 ] || exit 0
op_bin="$HOME/.op/bin/op"

set -- node join
[ -n "$name" ] && set -- "$@" --name "$name"
[ "$key" -eq 1 ] && set -- "$@" --key-stdin
out=$("$op_bin" "$@") || exit $?
printf '%s\n' "$out"

if [ -z "$name" ]; then
  name=$(printf '%s\n' "$out" | sed -n 's/^.*joined as op-\([a-z0-9-]*\).*$/\1/p' | head -1)
fi
[ -n "$name" ] || { echo "node-setup: joined, but the node's name was not in op's answer; run: op node join" >&2; exit 1; }
echo "on the chief: op node add $name"
