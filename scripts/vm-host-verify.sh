#!/usr/bin/env bash
# Check a host set up by scripts/vm-host-setup.sh: the units, the seal, the TAPs, the sandbox and
# the VMMs; with two running workers, probe from inside them that the internet and the LAN are reachable and the
# host and the other worker are not. Run it as root after the setup and after every reboot. Exit 0: every check passed.
set -uo pipefail

usage() {
  cat <<'USAGE'
Usage: sudo scripts/vm-host-verify.sh [--worker <host> --worker <host>] [--lan-ip <ip>]

  --worker <host>   a running worker VM of this node (op node ls); give two to probe the network from inside
  --lan-ip <ip>     this host's LAN address to probe (default the address of the default route's device)
USAGE
}

readonly MARKER="/etc/op-vm/managed"
readonly POOL="/etc/op-vm/pool.conf"
readonly KERNEL="/usr/local/share/cloud-hypervisor/vmlinux"
readonly KERNEL_SHA256="77690853bc1ebe56aa316e602c3b98f8cbb708c280980d90c4e4d00169ae15e4"
readonly CHV_VERSION="v55.0"
readonly BRIDGE="op-vm-br0"
readonly GW="10.77.0.1"
# A blocked probe must time out: the seal drops, so a connect waits. A refusal or an answer means it was reached.
readonly PROBE_WAIT=3
readonly TIMED_OUT=124

workers=()
lan_ip=""
while [ $# -gt 0 ]; do
  case "$1" in
    --worker) [ $# -ge 2 ] || { usage >&2; exit 2; }; workers+=("$2"); shift 2 ;;
    --lan-ip) [ $# -ge 2 ] || { usage >&2; exit 2; }; lan_ip=$2; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done
[ "$(id -u)" -eq 0 ] || { echo "vm-host-verify: run it as root" >&2; exit 2; }
[ -f "$MARKER" ] || { echo "vm-host-verify: $MARKER is missing: run scripts/vm-host-setup.sh first" >&2; exit 2; }
[ "${#workers[@]}" -eq 0 ] || [ "${#workers[@]}" -eq 2 ] || { echo "vm-host-verify: give two --worker hosts, or none" >&2; exit 2; }

user=$(sed -n 's/^USER=//p' "$MARKER")
uid=$(id -u "$user")
home=$(getent passwd "$user" | cut -d: -f6)
op="$home/.op/bin/op"
[ -x "$op" ] || op=$(command -v op || true)
failed=0

pass() { printf 'PASS %s\n' "$*"; }
fail() { printf 'FAIL %s\n' "$*"; failed=1; }
check() { local what=$1; shift; if "$@" >/dev/null 2>&1; then pass "$what"; else fail "$what"; fi; }

# as_user runs op as the account that runs the node.
as_user() { runuser -u "$user" -- env HOME="$home" PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin "$op" "$@"; }

# guest_rc runs a shell command in a worker VM and prints its exit code.
guest_rc() {
  local out
  out=$(as_user container shell "$1" -- sh -c "$2; echo \"rc=\$?\"" 2>/dev/null)
  printf '%s\n' "$out" | sed -n 's/^rc=//p' | tail -n 1
}

connect() { printf "timeout %s bash -c 'exec 3<>/dev/tcp/%s/%s'" "$PROBE_WAIT" "$1" "$2"; }

assert_blocked() {
  local worker=$1 label=$2 ip=$3 port=$4 rc
  rc=$(guest_rc "$worker" "$(connect "$ip" "$port")")
  if [ "$rc" = "$TIMED_OUT" ]; then
    pass "blocked: $label ($ip:$port timed out)"
  else
    fail "not blocked: $label ($ip:$port gave rc '${rc:-none}', want the timeout's $TIMED_OUT)"
  fi
}

echo "== units and seal"
check "op-vm-net.service active" systemctl is-active --quiet op-vm-net.service
check "op-vm-wan-refresh.timer active" systemctl is-active --quiet op-vm-wan-refresh.timer
check "nft table inet op_vm loaded" nft list table inet op_vm
check "nft table bridge op_vm_l2 loaded" nft list table bridge op_vm_l2
check "bridge $BRIDGE up with $GW" sh -c "ip -o link show dev $BRIDGE | grep -q '<[^>]*[<,]UP[,>]' && ip -4 -o addr show dev $BRIDGE | grep -q ' $GW/'"
check "net.ipv4.ip_forward is 1" grep -qx 1 /proc/sys/net/ipv4/ip_forward
while read -r slot tap _; do
  case "$slot" in ''|'#'*) continue ;; esac
  if [ "$(cat "/sys/class/net/$tap/owner" 2>/dev/null)" = "$uid" ] && bridge -d link show dev "$tap" | grep -q 'isolated on'; then
    pass "$tap owned by $user and isolated on the bridge"
  else
    fail "$tap missing, not owned by $user, or not isolated"
  fi
done <"$POOL"

echo "== VMM, kernel and tools"
check "pinned kernel $KERNEL" sh -c "sha256sum $KERNEL | grep -q ^$KERNEL_SHA256"
check "cloud-hypervisor $CHV_VERSION" sh -c "cloud-hypervisor --version | grep -q $CHV_VERSION"
check "git installed" command -v git

echo "== op-node.service sandbox and slice"
if systemctl cat op-node.service >/dev/null 2>&1; then
  check "op-node.service active" systemctl is-active --quiet op-node.service
  for want in NoNewPrivileges=no ProtectSystem=strict ProtectHome=yes PrivateTmp=yes Slice=op-workers.slice AmbientCapabilities= DevicePolicy=closed ProtectKernelTunables=no ProtectKernelLogs=no ProtectHostname=no RestrictSUIDSGID=no; do
    check "op-node.service $want" sh -c "systemctl show op-node.service -p ${want%%=*} | grep -qx '$want'"
  done
  check "op-node.service CapabilityBoundingSet=cap_dac_override cap_setgid cap_setuid cap_sys_admin" sh -c "systemctl show op-node.service -p CapabilityBoundingSet | grep -qx 'CapabilityBoundingSet=cap_dac_override cap_setgid cap_setuid cap_sys_admin'"
  check "op-node.service cannot see /etc/pve" sh -c "systemctl show op-node.service -p InaccessiblePaths | grep -q /etc/pve"
  check "op-workers.slice has a MemoryMax" sh -c "systemctl show op-workers.slice -p MemoryMax | grep -qv '=infinity'"
else
  pass "no op-node.service (op runs elsewhere); sandbox not checked"
fi

echo "== VMMs: unprivileged, in the slice, none orphaned"
vmms=0
# By the program in argv[0]: the kernel cuts a process name at 15 characters, and cloud-hypervisor is 16.
for pid in $(ps -eo pid=,args= | awk '$2 ~ /(^|\/)cloud-hypervisor$/ { print $1 }'); do
  vmms=$((vmms + 1))
  api=$(tr '\0' '\n' <"/proc/$pid/cmdline" | grep -A1 -x -- --api-socket | sed -n 's/^path=//p')
  dir=$(dirname "$api")
  if [ "$(stat -c %u "/proc/$pid")" != "$uid" ]; then
    fail "VMM $pid does not run as $user"
  elif [ "$(awk '/^CapEff:/ { print $2 }' "/proc/$pid/status")" != 0000000000000000 ]; then
    fail "VMM $pid holds capabilities"
  elif [ "${dir#"$home"/.op/vm/instances/}" = "$dir" ] || [ ! -f "$dir/instance.json" ]; then
    fail "VMM $pid is an orphan: no VM record at $dir"
  elif systemctl cat op-node.service >/dev/null 2>&1 && ! grep -q 'op-workers.slice' "/proc/$pid/cgroup"; then
    fail "VMM $pid is outside op-workers.slice: something other than the node started it; restart op-node.service, then the worker"
  else
    pass "VMM $pid of $(basename "$dir"): $user, no capabilities, in the slice"
  fi
done
[ "$vmms" -gt 0 ] || pass "no VMM runs"

if [ "${#workers[@]}" -eq 2 ]; then
  a=${workers[0]}
  b=${workers[1]}
  echo "== network from $a"
  # The other worker's address: its lease names its TAP, the pool its address.
  b_ip=""
  for lease in "$home/.op/vm/leases/"*; do
    [ "$(cat "$lease" 2>/dev/null)" = "$b" ] || continue
    b_ip=$(awk -v t="$(basename "$lease")" '$2 == t { print $3 }' "$POOL")
  done
  [ -n "$lan_ip" ] || lan_ip=$(ip -4 -br addr show dev "$(ip -4 route show default | awk '{ print $5; exit }')" | awk '{ split($3, a, "/"); print a[1] }')
  rc=$(guest_rc "$a" "$(connect 1.1.1.1 443)")
  if [ "$rc" = 0 ]; then pass "internet: 1.1.1.1:443 reached"; else fail "internet: 1.1.1.1:443 gave rc '${rc:-none}'"; fi
  assert_blocked "$a" "this host on the bridge" "$GW" 22
  assert_blocked "$a" "this host's LAN address, SSH" "$lan_ip" 22
  assert_blocked "$a" "this host's LAN address" "$lan_ip" 8006
  assert_blocked "$a" "link-local metadata" 169.254.169.254 80
  if [ -n "$b_ip" ]; then
    assert_blocked "$a" "the other worker $b" "$b_ip" 22
  else
    fail "no lease names $b: is it running?"
  fi
  echo "== tailnet"
  for w in "$a" "$b"; do
    if as_user node ls --json | perl -MJSON::PP -e '$d = decode_json(join "", <STDIN>); exit !grep { $_->{name} eq $ARGV[0] && grep { $_ eq "tag:op-worker" } @{ $_->{mesh}{tags} || [] } } @{ $d->{hosts} || [] }' "$w"; then
      pass "$w is on the tailnet as tag:op-worker"
    else
      fail "$w is not on the tailnet as tag:op-worker"
    fi
  done
fi

if [ "$failed" -eq 0 ]; then
  echo "ALL CHECKS PASSED"
else
  echo "SOME CHECKS FAILED"
fi
exit "$failed"
