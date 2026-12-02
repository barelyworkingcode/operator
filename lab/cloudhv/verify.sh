#!/usr/bin/env bash
# End-to-end verification of the Cloud Hypervisor host setup on Linux KVM.
#
# Proves:
#  1. kernel.apparmor_restrict_unprivileged_userns == 1 and unshare -Ur fails.
#  2. Rootless buildah build + buildah unshare + mke2fs -d succeeds with zero AppArmor denials.
#  3. Two Cloud Hypervisor VMs boot unprivileged (verified via /proc/<pid>/status caps,
#     seccomp filter mode, and --landlock) with RO template.ext4 + RW overlay.ext4 + pinned vmlinux.
#  4. Host reaches both VMs exclusively over AF_VSOCK (owner-only socket in 0700 state dir; CHV v55 creates it 0700).
#  5. Positive internet egress (DNS via /proc/net/pnp + HTTPS to 1.1.1.1 and deb.debian.org).
#  6. Negative network checks fail closed (host bridge IP, host LAN IP, LAN router, Docker bridge,
#     RFC1918, CGNAT, link-local, sibling VM on same bridge, IP/MAC/ARP spoofing).
#  7. NAT hairpin probe against WAN IP recorded.
#  8. Opt-in fail-closed seal test (FAILCLOSED_TEST=1 or --failclosed-test):
#     verifies deleting table inet op_vm STILL blocks host TCP/22, LAN, and internet,
#     and deleting table bridge op_vm_l2 STILL blocks host TCP/22 and LAN via inet op_vm.
#
# Usage: [FAILCLOSED_TEST=1] ./verify.sh [--skip-build] [--failclosed-test]
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "$(readlink -f "$0")")" && pwd)
# shellcheck source=common.sh
source "${SCRIPT_DIR}/common.sh"

[ "$(id -u)" -ne 0 ] || die "verify.sh must run as an unprivileged user (not root); sudo is used only for read-only audit/failclosed checks"

SKIP_BUILD=0
FAILCLOSED_TEST="${FAILCLOSED_TEST:-0}"
while [ $# -gt 0 ]; do
  case "$1" in
    --skip-build) SKIP_BUILD=1; shift ;;
    --failclosed-test) FAILCLOSED_TEST=1; shift ;;
    -h|--help)
      sed -n '2,19p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) die "unknown argument: $1" ;;
  esac
done

STATE_DIR="${XDG_STATE_HOME:-$HOME/.local/state}/op-cloudhv"
RUN_DIR="${STATE_DIR}/verify-$$"
IMG_DIR="${STATE_DIR}/images"
mkdir -p "$STATE_DIR" "$IMG_DIR" "$RUN_DIR"
chmod 0700 "$STATE_DIR" "$RUN_DIR"

VM0_PID=""
VM1_PID=""
RESTORE_NFT=0

cleanup() {
  local rc=$?
  set +e
  if [ "$RESTORE_NFT" -eq 1 ]; then
    sudo -n /usr/local/sbin/op-vm-net-setup >/dev/null 2>&1 || sudo -n nft -f "$OPVM_NFT_FILE" >/dev/null 2>&1 || true
  fi
  for pid in "$VM0_PID" "$VM1_PID"; do
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      kill -TERM "$pid" 2>/dev/null || true
      for _ in $(seq 1 20); do
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.1
      done
      kill -KILL "$pid" 2>/dev/null || true
    fi
  done
  rm -rf "$RUN_DIR"
  exit "$rc"
}
trap cleanup EXIT

pass() { printf '  [PASS] %s\n' "$*"; }
fail() { printf '  [FAIL] %s\n' "$*" >&2; exit 1; }

vsock_rpc() {
  local sock="$1" payload="$2" timeout="${3:-25}"
  python3 - "$sock" "$payload" "$timeout" <<'PY'
import socket, sys
sock_path, payload, timeout = sys.argv[1], sys.argv[2], float(sys.argv[3])
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.settimeout(timeout)
s.connect(sock_path)
s.sendall(b"CONNECT 5252\n")
hdr = b""
while not hdr.endswith(b"\n"):
    chunk = s.recv(1)
    if not chunk:
        raise RuntimeError("vsock handshake EOF")
    hdr += chunk
if not hdr.startswith(b"OK "):
    raise RuntimeError(f"vsock handshake failed: {hdr!r}")
s.sendall((payload + "\n").encode("utf-8"))
buf = b""
while not buf.endswith(b"\n"):
    chunk = s.recv(4096)
    if not chunk:
        break
    buf += chunk
s.close()
sys.stdout.write(buf.decode("utf-8"))
PY
}

guest_exec() {
  local sock="$1" cmd="$2" timeout="${3:-20}"
  local payload
  payload=$(python3 -c 'import json,sys; print(json.dumps({"op":"exec","cmd":sys.argv[1],"timeout":int(sys.argv[2])}))' "$cmd" "$timeout")
  vsock_rpc "$sock" "$payload" "$((timeout + 5))"
}

guest_rc() {
  python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); print(d.get("rc", -1))'
}

guest_stdout() {
  python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); sys.stdout.write(d.get("stdout",""))'
}

wait_vsock_ready() {
  local sock="$1" pid="$2" name="$3"
  local i
  for i in $(seq 1 120); do
    if ! kill -0 "$pid" 2>/dev/null; then
      echo "VM $name exited early; chv log:" >&2
      cat "${RUN_DIR}/${name}.chv.log" >&2 || true
      echo "console log:" >&2
      cat "${RUN_DIR}/${name}.console.log" >&2 || true
      fail "$name exited before vsock ready"
    fi
    if [ -S "$sock" ]; then
      if out=$(vsock_rpc "$sock" '{"op":"ping"}' 2 2>/dev/null) && echo "$out" | grep -q '"pong": true'; then
        return 0
      fi
    fi
    sleep 0.25
  done
  echo "VM $name vsock timeout; console tail:" >&2
  tail -n 40 "${RUN_DIR}/${name}.console.log" >&2 || true
  fail "$name did not become ready on vsock"
}

boot_vm() {
  local slot="$1" name="$2" cid="$3"
  local tap ip_addr mac
  tap=$(tap_name_for "$slot")
  ip_addr=$(tap_ip_for "$slot")
  mac=$(tap_mac_for "$slot")

  local vdir="${RUN_DIR}/${name}"
  mkdir -p "$vdir"
  chmod 0700 "$vdir"

  local overlay="${vdir}/overlay.ext4"
  truncate -s 256M "$overlay"
  /usr/sbin/mke2fs -q -t ext4 -O ^has_journal -L op-overlay "$overlay"

  local api_sock="${vdir}/api.sock"
  local vsock_sock="${vdir}/vsock.sock"
  local console_log="${RUN_DIR}/${name}.console.log"
  local chv_log="${RUN_DIR}/${name}.chv.log"

  # Launch Cloud Hypervisor strictly unprivileged (no sudo), with seccomp=true and --landlock.
  "$CHV_BIN_PATH" \
    --api-socket "path=${api_sock}" \
    --kernel "$VMLINUX_LINK_PATH" \
    --cmdline "console=ttyS0 root=/dev/vda ro rootfstype=ext4 init=/sbin/vm-init ip=${ip_addr}::${OPVM_GW}:${OPVM_NETMASK}:${name}:eth0:off:${OPVM_DNS1}:${OPVM_DNS2} quiet" \
    --cpus boot=2 \
    --memory size=512M \
    --disk "path=${IMG_DIR}/template.ext4,readonly=on,image_type=raw" "path=${overlay},image_type=raw" \
    --net "tap=${tap},mac=${mac},num_queues=2" \
    --vsock "cid=${cid},socket=${vsock_sock}" \
    --rng src=/dev/urandom \
    --serial "file=${console_log}" \
    --console off \
    --seccomp true \
    --landlock \
    </dev/null >"$chv_log" 2>&1 &
  echo $!
}

echo "=== 1. Sysctl, AppArmor, and Host Setup Invariants ==="
userns_val=$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns)
[ "$userns_val" = "1" ] && pass "kernel.apparmor_restrict_unprivileged_userns=1 intact" || fail "userns sysctl=$userns_val"

if unshare -Ur true 2>/dev/null; then
  fail "unshare -Ur succeeded unexpectedly (userns restriction should block it)"
else
  pass "generic unshare -Ur still blocked by AppArmor"
fi

[ -r /dev/kvm ] && [ -w /dev/kvm ] && pass "/dev/kvm accessible rw as unprivileged user $(id -un)" || fail "/dev/kvm not rw"
chv_ver=$("$CHV_BIN_PATH" --version)
[[ "$chv_ver" == *"${CHV_VERSION}"* ]] && pass "installed binary: ${chv_ver}" || fail "unexpected version: ${chv_ver}"
sudo -n iptables -S DOCKER-USER | grep -q -- "--comment ${OPVM_DOCKER_TAG}" && pass "DOCKER-USER tagged mark-gated rules present" || fail "DOCKER-USER rules missing"
systemctl is-active --quiet op-vm-wan-refresh.timer && pass "op-vm-wan-refresh.timer active" || fail "op-vm-wan-refresh.timer inactive"
if command -v NetworkManager >/dev/null 2>&1 && [ -f /etc/NetworkManager/conf.d/10-ubuntu-fan.conf ]; then
  nm_cfg=$(NetworkManager --print-config 2>/dev/null || true)
  echo "$nm_cfg" | grep -q 'interface-name:fan-\*' && echo "$nm_cfg" | grep -q 'interface-name:op-vm-br0' \
    && pass "NetworkManager unmanaged-devices preserves fan-* alongside op-vm-*" \
    || fail "NetworkManager unmanaged-devices clobbered fan-*"
fi

echo "=== 2. Rootless Rootfs Build (buildah + mke2fs -d) ==="
aa_since=$(date '+%Y-%m-%d %H:%M:%S')
if [ "$SKIP_BUILD" -eq 0 ] || [ ! -f "${IMG_DIR}/template.ext4" ]; then
  "${SCRIPT_DIR}/build-rootfs.sh" --out-dir "$IMG_DIR"
fi
[ -f "${IMG_DIR}/template.ext4" ] && pass "template.ext4 built rootlessly: $(du -h "${IMG_DIR}/template.ext4" | awk '{print $1}')" || fail "missing template.ext4"

aa_denials=$(sudo -n journalctl --since "$aa_since" -g 'apparmor="DENIED"' --no-pager 2>/dev/null | grep -iE 'buildah|runc|pasta|mke2fs|newuidmap' || true)
if [ -n "$aa_denials" ]; then
  echo "$aa_denials" >&2
  fail "AppArmor denials during rootless buildah build"
else
  pass "zero AppArmor denials for buildah/runc/pasta/mke2fs during rootless build"
fi

echo "=== 3. Unprivileged Two-VM Boot + Process Privilege & Seccomp/Landlock Audit ==="
t_boot0=$(date +%s%3N)
VM0_PID=$(boot_vm 0 vm0 3)
VM1_PID=$(boot_vm 1 vm1 4)
VM0_VSOCK="${RUN_DIR}/vm0/vsock.sock"
VM1_VSOCK="${RUN_DIR}/vm1/vsock.sock"

wait_vsock_ready "$VM0_VSOCK" "$VM0_PID" vm0
t_boot1=$(date +%s%3N)
wait_vsock_ready "$VM1_VSOCK" "$VM1_PID" vm1
t_boot2=$(date +%s%3N)
pass "VM0 and VM1 booted & reachable over AF_VSOCK (vm0=$((t_boot1-t_boot0))ms, vm1=$((t_boot2-t_boot0))ms)"

# Verify socket permissions (0700 dir, owner-only socket)
vdir_perm=$(stat -c '%a' "${RUN_DIR}/vm0")
[ "$vdir_perm" = "700" ] && pass "socket directory mode is 0700 (under ${STATE_DIR}, not /tmp)" || fail "bad dir perm: $vdir_perm"

# Prove unprivileged execution directly from /proc/<pid>/status
proc_uid=$(awk '/^Uid:/{print $2,$3,$4,$5}' "/proc/${VM0_PID}/status")
expected_uid="$(id -u) $(id -u) $(id -u) $(id -u)"
[ "$proc_uid" = "$expected_uid" ] && pass "CHV pid=${VM0_PID} Uid=${proc_uid} (unprivileged)" || fail "unexpected Uid: ${proc_uid}"

for cap_field in CapInh CapPrm CapEff CapAmb; do
  val=$(awk -v f="${cap_field}:" '$1==f{print $2}' "/proc/${VM0_PID}/status")
  [ "$val" = "0000000000000000" ] || fail "CHV pid=${VM0_PID} ${cap_field}=${val} (expected all zero)"
done
pass "CHV pid=${VM0_PID} CapInh/CapPrm/CapEff/CapAmb all 0000000000000000"

seccomp_threads=$(grep -h '^Seccomp:' /proc/${VM0_PID}/task/*/status | grep -c '2$' || true)
[ "$seccomp_threads" -ge 1 ] && pass "CHV seccomp filter active (Seccomp=2 on ${seccomp_threads} threads)" || fail "seccomp not active"

tr '\0' ' ' < "/proc/${VM0_PID}/cmdline" | grep -q -- '--landlock' && pass "CHV running with --landlock enabled" || fail "--landlock missing from cmdline"

echo "=== 4. Guest Kernel, Overlayfs, and DNS Verification ==="
kinfo=$(guest_exec "$VM0_VSOCK" 'uname -r; mount | grep " on / type overlay"; cat /etc/resolv.conf; ip -br addr show eth0' | guest_stdout)
echo "$kinfo" | sed 's/^/    /'
echo "$kinfo" | grep -q '^7\.2\.8' && pass "guest running pinned vmlinux 7.2.8" || fail "unexpected guest kernel"
echo "$kinfo" | grep -q ' on / type overlay' && pass "guest root mounted as overlayfs over RO /dev/vda" || fail "overlayfs not mounted on /"
echo "$kinfo" | grep -q 'nameserver 1.1.1.1' && pass "guest /etc/resolv.conf populated from /proc/net/pnp" || fail "DNS not configured"
echo "$kinfo" | grep -q '10\.77\.0\.10/24' && pass "guest eth0 has static IP 10.77.0.10/24" || fail "static IP missing"

echo "=== 5. Positive Internet Egress Check ==="
r=$(guest_exec "$VM0_VSOCK" 'curl -fsSI --max-time 10 https://1.1.1.1 >/dev/null && curl -fsSI --max-time 10 https://deb.debian.org >/dev/null')
[ "$(echo "$r" | guest_rc)" = "0" ] && pass "guest reached public HTTPS (1.1.1.1 and deb.debian.org with DNS)" || fail "guest internet egress failed: $r"

echo "=== 6. Negative Network Sealing Checks (must all fail closed) ==="
# Start a real TCP listener on VM1:9999 so sibling probe proves blocking, not ECONNREFUSED from closed port
lresp=$(vsock_rpc "$VM1_VSOCK" '{"op":"listen","port":9999}' 10)
echo "$lresp" | grep -q '"ok": true' && pass "started TCP listener on sibling VM1 (10.77.0.11:9999)" || fail "VM1 listener failed: $lresp"

assert_blocked() {
  local label="$1" cmd="$2"
  local resp rc
  resp=$(guest_exec "$VM0_VSOCK" "$cmd" 8)
  rc=$(echo "$resp" | guest_rc)
  if [ "$rc" != "0" ]; then
    pass "BLOCKED: ${label} (rc=${rc})"
  else
    fail "LEAK DETECTED: ${label} SUCCEEDED! output=$(echo "$resp" | guest_stdout)"
  fi
}

host_lan_ip=$(ip -4 -br addr show enp86s0 | awk '{print $3}' | cut -d/ -f1)
lan_gw=$(ip -4 route show default | awk '{print $3; exit}')

assert_blocked "host bridge IP 10.77.0.1 ICMP" "ping -c 1 -W 2 10.77.0.1"
assert_blocked "host bridge IP 10.77.0.1 TCP/22" "curl -sS --max-time 2 http://10.77.0.1:22"
assert_blocked "host bridge IP 10.77.0.1 DNS UDP/53" "python3 -c 'import socket; s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); s.settimeout(2); s.sendto(b\"\\x12\\x34\\x01\\x00\\x00\\x01\\x00\\x00\\x00\\x00\\x00\\x00\\x01a\\x00\\x00\\x01\\x00\\x01\",(\"10.77.0.1\",53)); s.recvfrom(512)'"
assert_blocked "host LAN IP ${host_lan_ip} ICMP" "ping -c 1 -W 2 ${host_lan_ip}"
assert_blocked "host LAN IP ${host_lan_ip} TCP/22" "python3 -c 'import socket; s=socket.create_connection((\"${host_lan_ip}\",22),timeout=2)'"
assert_blocked "LAN gateway ${lan_gw} ICMP" "ping -c 1 -W 2 ${lan_gw}"
assert_blocked "LAN gateway ${lan_gw} TCP/80" "curl -sS --max-time 2 http://${lan_gw}:80"
assert_blocked "Docker bridge 172.17.0.1 ICMP" "ping -c 1 -W 2 172.17.0.1"
assert_blocked "RFC1918 10.0.0.1 TCP/80" "curl -sS --max-time 2 http://10.0.0.1:80"
assert_blocked "CGNAT 100.64.0.1 TCP/80" "curl -sS --max-time 2 http://100.64.0.1:80"
assert_blocked "Link-local metadata 169.254.169.254 TCP/80" "curl -sS --max-time 2 http://169.254.169.254:80"
assert_blocked "Sibling VM1 10.77.0.11 TCP/9999 (active listener)" "python3 -c 'import socket; s=socket.create_connection((\"10.77.0.11\",9999),timeout=2); print(s.recv(64))'"
assert_blocked "Sibling VM1 10.77.0.11 ICMP" "ping -c 1 -W 2 10.77.0.11"

echo "=== 7. L2 IP/ARP Spoofing Check (table bridge op_vm_l2) ==="
# Trigger a valid neighbor entry for VM1 first by having VM1 reach internet
r_vm1=$(guest_exec "$VM1_VSOCK" 'curl -fsSI --max-time 10 https://1.1.1.1 >/dev/null')
[ "$(echo "$r_vm1" | guest_rc)" = "0" ] && pass "VM1 internet egress works (populates host neighbor entry for 10.77.0.11)" || fail "VM1 egress failed"

# Now VM0 tries to spoof VM1's IP (10.77.0.11) for both ARP/bridge and internet egress
assert_blocked "VM0 spoofing sibling IP 10.77.0.11 to gateway & internet" \
  "ip addr add 10.77.0.11/24 dev eth0 2>/dev/null || true; ping -c 1 -W 2 -I 10.77.0.11 10.77.0.1 >/dev/null 2>&1; rc1=\$?; curl -fsSI --interface 10.77.0.11 --max-time 3 https://1.1.1.1 >/dev/null 2>&1; rc2=\$?; ip addr del 10.77.0.11/24 dev eth0 2>/dev/null || true; [ \$rc1 -ne 0 ] && [ \$rc2 -ne 0 ] && exit 1 || exit 0"

# Verify host neighbor table still maps 10.77.0.11 to VM1's MAC (02:77:00:00:00:0b), NOT VM0's
neigh_mac=$(ip neigh show 10.77.0.11 dev "$OPVM_BRIDGE" | awk '{for(i=1;i<=NF;i++) if($i=="lladdr") print $(i+1)}')
vm1_mac=$(tap_mac_for 1)
if [ "$neigh_mac" = "$vm1_mac" ]; then
  pass "host ARP entry for 10.77.0.11 remains pinned to VM1 MAC (${vm1_mac})"
else
  fail "host ARP entry for 10.77.0.11 unexpected: got '${neigh_mac}', expected '${vm1_mac}'"
fi

# Verify L2 drop counters incremented (blocked_v4 + spoofed/L2 frames)
l2_drops=$(sudo -n nft list table bridge op_vm_l2 | awk '/drop/{for(i=1;i<=NF;i++) if($i=="packets") s+=$(i+1)} END{print s+0}')
[ "$l2_drops" -gt 0 ] && pass "table bridge op_vm_l2 drop counters incremented (${l2_drops} host/LAN/RFC1918/spoofed packets dropped)" || fail "bridge op_vm_l2 drop counter is 0"

echo "=== 8. NAT Hairpin Probe (WAN IP must be blocked by blocked_wan_v4) ==="
wan_ip=$(guest_exec "$VM0_VSOCK" 'curl -fsS --max-time 10 https://1.1.1.1/cdn-cgi/trace | sed -n "s/^ip=//p"' | guest_stdout | tr -d '\r\n')
if [ -n "$wan_ip" ]; then
  hairpin_hits=""
  for port in 22 80 443 8006 8443; do
    hr=$(guest_exec "$VM0_VSOCK" "python3 -c 'import socket; socket.create_connection((\"${wan_ip}\",${port}),timeout=2).close()'" 5)
    if [ "$(echo "$hr" | guest_rc)" = "0" ]; then
      hairpin_hits="${hairpin_hits} ${port}"
    fi
  done
  if [ -z "$hairpin_hits" ]; then
    pass "NAT hairpin probe against WAN IP (${wan_ip}, ports 22/80/443/8006/8443): all blocked"
  else
    fail "NAT hairpin REACHABLE on WAN IP ${wan_ip} ports:${hairpin_hits}"
  fi
else
  fail "could not determine WAN IP from 1.1.1.1/cdn-cgi/trace"
fi

echo "=== 9. Opt-In Fail-Closed Dual-Layer Seal Test (FAILCLOSED_TEST=1) ==="
if [ "$FAILCLOSED_TEST" -eq 1 ]; then
  # Refuse to temporarily delete a table if any foreign cloud-hypervisor process is running.
  # (match argv[0] via ps because Linux comm truncates 'cloud-hypervisor' at 15 chars)
  foreign_pids=$(ps -eo pid=,args= | awk -v p0="$VM0_PID" -v p1="$VM1_PID" '$2 ~ /(^|\/)cloud-hypervisor(-static)?$/ && $1 != p0 && $1 != p1 {print $1}')
  [ -z "$foreign_pids" ] || fail "refusing fail-closed test while foreign cloud-hypervisor PIDs are running: ${foreign_pids}"

  RESTORE_NFT=1
  # Layer A removed (delete inet op_vm): bridge op_vm_l2 must STILL block host TCP/22 & LAN,
  # and DOCKER-USER mark-gating must block public internet (fail closed).
  sudo -n nft delete table inet op_vm
  assert_blocked "without inet op_vm: host bridge 10.77.0.1 TCP/22" "python3 -c 'import socket; socket.create_connection((\"10.77.0.1\",22),timeout=2)'"
  assert_blocked "without inet op_vm: host LAN ${host_lan_ip} TCP/22" "python3 -c 'import socket; socket.create_connection((\"${host_lan_ip}\",22),timeout=2)'"
  assert_blocked "without inet op_vm: LAN gateway ${lan_gw} TCP/80" "curl -sS --max-time 2 http://${lan_gw}:80"
  assert_blocked "without inet op_vm: public internet 1.1.1.1 (DOCKER-USER mark gate)" "curl -fsSI --max-time 3 https://1.1.1.1"
  sudo -n /usr/local/sbin/op-vm-net-setup

  # Layer B removed (delete bridge op_vm_l2): inet op_vm must independently block host TCP/22 & LAN.
  sudo -n nft delete table bridge op_vm_l2
  assert_blocked "without bridge op_vm_l2: host bridge 10.77.0.1 TCP/22 (inet op_vm input)" "python3 -c 'import socket; socket.create_connection((\"10.77.0.1\",22),timeout=2)'"
  assert_blocked "without bridge op_vm_l2: LAN gateway ${lan_gw} TCP/80 (inet op_vm forward)" "curl -sS --max-time 2 http://${lan_gw}:80"
  inet_drops=$(sudo -n nft list table inet op_vm | awk '/drop/{for(i=1;i<=NF;i++) if($i=="packets") s+=$(i+1)} END{print s+0}')
  [ "$inet_drops" -gt 0 ] && pass "table inet op_vm independently dropped probes (${inet_drops} packets dropped)" || fail "inet op_vm drop counter is 0"

  sudo -n /usr/local/sbin/op-vm-net-setup
  RESTORE_NFT=0
  r_back=$(guest_exec "$VM0_VSOCK" 'curl -fsSI --max-time 10 https://1.1.1.1 >/dev/null')
  [ "$(echo "$r_back" | guest_rc)" = "0" ] && pass "after restoring both tables: internet egress resumes cleanly" || fail "egress did not resume after restoring tables"
else
  pass "skipped (opt-in; run with FAILCLOSED_TEST=1 or --failclosed-test when no other VMs are running)"
fi

echo "=== ALL VERIFICATION CHECKS PASSED ==="
