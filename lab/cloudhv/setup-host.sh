#!/usr/bin/env bash
#
# Usage: sudo [OPVM_USER=<user>] [OPVM_TAP_COUNT=8] ./setup-host.sh
#
# Safety invariants:
# - Never modifies kernel.apparmor_restrict_unprivileged_userns or net.ipv4.ip_forward.
# - Never creates /etc/sysctl.d/* files.
# - Never restarts NetworkManager, docker, or libvirtd.
# - Never flushes global nftables rulesets or foreign iptables chains.
# - Refuses to adopt pre-existing unmanaged op-vm-* objects if managed.marker is absent.
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "$(readlink -f "$0")")" && pwd)
# shellcheck source=common.sh
source "${SCRIPT_DIR}/common.sh"

[ "$(id -u)" -eq 0 ] || die "must run as root (use: sudo $0)"

OPVM_USER="${OPVM_USER:-${SUDO_USER:-}}"
[ -n "$OPVM_USER" ] || die "OPVM_USER is unset and SUDO_USER is empty; pass OPVM_USER=<non-root-user>"
[ "$OPVM_USER" != "root" ] || die "OPVM_USER must be an unprivileged user, not root"
id "$OPVM_USER" >/dev/null 2>&1 || die "user '$OPVM_USER' does not exist"
id -nG "$OPVM_USER" | tr ' ' '\n' | grep -qx kvm || die "user '$OPVM_USER' is not in the 'kvm' group"
[ -c /dev/kvm ] || die "/dev/kvm does not exist"

case "$OPVM_TAP_COUNT" in
  ''|*[!0-9]*) die "OPVM_TAP_COUNT must be a positive integer (got '$OPVM_TAP_COUNT')" ;;
esac
[ "$OPVM_TAP_COUNT" -ge 2 ] && [ "$OPVM_TAP_COUNT" -le 64 ] || die "OPVM_TAP_COUNT must be between 2 and 64"

# Required host tools
for cmd in curl sha256sum ip bridge nft iptables apparmor_parser aa-status systemctl buildah mke2fs; do
  command -v "$cmd" >/dev/null 2>&1 || die "required command missing: $cmd"
done

# Assert sysctl invariants without ever modifying them
if [ -r /proc/sys/kernel/apparmor_restrict_unprivileged_userns ]; then
  userns_val=$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns)
  [ "$userns_val" = "1" ] || die "expected kernel.apparmor_restrict_unprivileged_userns=1, got '$userns_val' (refusing to proceed)"
fi

ip_fwd=$(cat /proc/sys/net/ipv4/ip_forward)
[ "$ip_fwd" = "1" ] || die "net.ipv4.ip_forward is '$ip_fwd' (not 1); refusing to alter host-wide sysctl — fail closed"

# Refuse to adopt pre-existing unmanaged op-vm-* objects if managed.marker is absent
check_no_unmanaged_objects() {
  if [ -f "$OPVM_MARKER" ]; then
    return 0
  fi

  local conflicts=()
  ip link show "$OPVM_BRIDGE" >/dev/null 2>&1 && conflicts+=("link:$OPVM_BRIDGE")
  local i tap
  for ((i = 0; i < OPVM_TAP_COUNT; i++)); do
    tap=$(tap_name_for "$i")
    ip link show "$tap" >/dev/null 2>&1 && conflicts+=("link:$tap")
  done
  local f
  for f in "$OPVM_NFT_FILE" "$OPVM_NM_CONF" "$OPVM_SYSTEMD_UNIT" "$OPVM_WAN_SERVICE" "$OPVM_WAN_TIMER" "$OPVM_NET_SETUP" "$OPVM_NET_TEARDOWN" "$OPVM_WAN_REFRESH" "$OPVM_POOL_CONF" "$OPVM_APPARMOR_MANAGED"; do
    [ -e "$f" ] && conflicts+=("file:$f")
  done
  nft list table inet op_vm >/dev/null 2>&1 && conflicts+=("nft:inet/op_vm")
  nft list table bridge op_vm_l2 >/dev/null 2>&1 && conflicts+=("nft:bridge/op_vm_l2")
  if iptables -S DOCKER-USER >/dev/null 2>&1 && iptables -S DOCKER-USER | grep -q -- "--comment ${OPVM_DOCKER_TAG}"; then
    conflicts+=("iptables:DOCKER-USER:${OPVM_DOCKER_TAG}")
  fi
  if [ -e "$CHV_BIN_PATH" ] && [ "$(sha256sum "$CHV_BIN_PATH" | awk '{print $1}')" != "$CHV_BIN_SHA256" ]; then
    conflicts+=("binary:$CHV_BIN_PATH(checksum-mismatch)")
  fi
  if [ -e "$CH_REMOTE_PATH" ] && [ "$(sha256sum "$CH_REMOTE_PATH" | awk '{print $1}')" != "$CH_REMOTE_SHA256" ]; then
    conflicts+=("binary:$CH_REMOTE_PATH(checksum-mismatch)")
  fi

  if [ "${#conflicts[@]}" -gt 0 ]; then
    die "pre-existing unmanaged objects found without ${OPVM_MARKER}: ${conflicts[*]}"
  fi
}

check_subnet_available() {
  if ip -4 route show | grep -v "dev ${OPVM_BRIDGE} " | grep -qE '^10\.77\.0\.'; then
    die "subnet ${OPVM_SUBNET} conflicts with an existing route on another interface"
  fi
}

install_verified_artifact() {
  local url="$1" expected_sha="$2" dest="$3" mode="$4"
  local dir tmp actual_sha
  dir=$(dirname "$dest")
  mkdir -p "$dir"

  if [ -f "$dest" ]; then
    actual_sha=$(sha256sum "$dest" | awk '{print $1}')
    if [ "$actual_sha" = "$expected_sha" ]; then
      chmod "$mode" "$dest"
      chown root:root "$dest"
      log "verified existing $(basename "$dest") (sha256 OK)"
      return 0
    fi
  fi

  tmp=$(mktemp "${dir}/.$(basename "$dest").XXXXXX")
  # shellcheck disable=SC2064
  trap "rm -f '$tmp'" RETURN
  log "downloading $(basename "$dest") from $url"
  curl -fsSL --proto '=https' --tlsv1.2 -o "$tmp" "$url"
  actual_sha=$(sha256sum "$tmp" | awk '{print $1}')
  if [ "$actual_sha" != "$expected_sha" ]; then
    die "SHA-256 mismatch for $dest: expected $expected_sha, got $actual_sha"
  fi
  chmod "$mode" "$tmp"
  chown root:root "$tmp"
  mv -f "$tmp" "$dest"
  trap - RETURN
  log "installed $dest (sha256 verified)"
}

check_no_unmanaged_objects
check_subnet_available

# Record whether we created /etc/nftables.d; refuse pool count or owner changes without rollback first
NFT_DIR_CREATED=0
if [ -f "$OPVM_MARKER" ]; then
  PREV_TAP_COUNT=""
  PREV_OPVM_USER=""
  while IFS='=' read -r k v; do
    case "$k" in
      OPVM_TAP_COUNT) PREV_TAP_COUNT="$v" ;;
      OPVM_USER) PREV_OPVM_USER="$v" ;;
      NFT_DIR_CREATED) NFT_DIR_CREATED="$v" ;;
    esac
  done < "$OPVM_MARKER"
  if [ -n "$PREV_TAP_COUNT" ] && [ "$PREV_TAP_COUNT" != "$OPVM_TAP_COUNT" ]; then
    die "OPVM_TAP_COUNT changed (${PREV_TAP_COUNT} -> ${OPVM_TAP_COUNT}); run rollback-host.sh first so no stale TAP ports remain on ${OPVM_BRIDGE}"
  fi
  if [ -n "$PREV_OPVM_USER" ] && [ "$PREV_OPVM_USER" != "$OPVM_USER" ]; then
    die "OPVM_USER changed (${PREV_OPVM_USER} -> ${OPVM_USER}); run rollback-host.sh first"
  fi
else
  [ -d "$OPVM_NFT_DIR" ] || NFT_DIR_CREATED=1
fi

# 1. Install pinned, checksum-verified Cloud Hypervisor v55.0 + pinned vmlinux
install_verified_artifact "$CHV_BIN_URL" "$CHV_BIN_SHA256" "$CHV_BIN_PATH" 0755
install_verified_artifact "$CH_REMOTE_URL" "$CH_REMOTE_SHA256" "$CH_REMOTE_PATH" 0755
install_verified_artifact "$VMLINUX_URL" "$VMLINUX_SHA256" "$VMLINUX_VERSIONED_PATH" 0644
ln -sfn "$(basename "$VMLINUX_VERSIONED_PATH")" "$VMLINUX_LINK_PATH"

cat >"$CHV_MANIFEST_PATH" <<EOF
# Managed by operator lab/cloudhv/setup-host.sh
# Provenance & SHA-256 digests (source: GitHub release asset digests)

cloud-hypervisor:
  version: ${CHV_VERSION}
  release: ${CHV_RELEASE_URL}
  url: ${CHV_BIN_URL}
  sha256: ${CHV_BIN_SHA256}
  path: ${CHV_BIN_PATH}

ch-remote:
  version: ${CHV_VERSION}
  release: ${CHV_RELEASE_URL}
  url: ${CH_REMOTE_URL}
  sha256: ${CH_REMOTE_SHA256}
  path: ${CH_REMOTE_PATH}

vmlinux:
  tag: ${VMLINUX_TAG}
  published_at: ${VMLINUX_PUBLISHED}
  release: ${VMLINUX_RELEASE_URL}
  url: ${VMLINUX_URL}
  sha256: ${VMLINUX_SHA256}
  path: ${VMLINUX_VERSIONED_PATH}
  symlink: ${VMLINUX_LINK_PATH}
EOF
chmod 0644 "$CHV_MANIFEST_PATH"

chv_ver=$("$CHV_BIN_PATH" --version)
[[ "$chv_ver" == *"${CHV_VERSION}"* ]] || die "unexpected cloud-hypervisor --version: $chv_ver"
log "verified: $chv_ver"

# 2. Scoped buildah-only AppArmor profile (NEVER relax kernel.apparmor_restrict_unprivileged_userns)
APPARMOR_MODE=""
if [ -f "$OPVM_APPARMOR_DISTRO" ] && aa-status 2>/dev/null | grep -Eq '^[[:space:]]+buildah$'; then
  APPARMOR_MODE="distro:${OPVM_APPARMOR_DISTRO}"
  log "distro-managed AppArmor profile 'buildah' already loaded; leaving ${OPVM_APPARMOR_DISTRO} untouched"
else
  cat >"$OPVM_APPARMOR_MANAGED" <<'EOF'
# Managed by operator lab/cloudhv/setup-host.sh
# Scoped buildah-only AppArmor profile allowing unprivileged user namespaces
# while keeping kernel.apparmor_restrict_unprivileged_userns=1.

abi <abi/4.0>,
include <tunables/global>

profile op-buildah-userns /usr/bin/buildah flags=(unconfined) {
  userns,
  @{exec_path} mr,
}
EOF
  chmod 0644 "$OPVM_APPARMOR_MANAGED"
  apparmor_parser -r "$OPVM_APPARMOR_MANAGED"
  APPARMOR_MODE="managed:${OPVM_APPARMOR_MANAGED}"
  log "loaded managed buildah-only AppArmor profile ${OPVM_APPARMOR_MANAGED}"
fi

# 3. NetworkManager unmanaged-devices drop-in (+= preserves existing drop-ins like 10-ubuntu-fan.conf; NEVER restart NM)
if [ -d /etc/NetworkManager/conf.d ]; then
  cat >"$OPVM_NM_CONF" <<EOF
# Managed by operator lab/cloudhv/setup-host.sh
[keyfile]
unmanaged-devices+=interface-name:${OPVM_BRIDGE};interface-name:${OPVM_TAP_PREFIX}*
EOF
  chmod 0644 "$OPVM_NM_CONF"
  if command -v nmcli >/dev/null 2>&1 && systemctl is-active --quiet NetworkManager 2>/dev/null; then
    nmcli general reload conf
    log "reloaded NetworkManager configuration (conf only, no restart)"
  fi
fi

# 4. Pool configuration (/etc/op-vm/pool.conf)
install -d -m 0755 -o root -g root "$OPVM_ETC_DIR"
{
  echo "# Managed by operator lab/cloudhv/setup-host.sh"
  echo "# Columns: SLOT TAP IP CIDR GW MAC DNS1 DNS2"
  for ((i = 0; i < OPVM_TAP_COUNT; i++)); do
    tap=$(tap_name_for "$i")
    ip_addr=$(tap_ip_for "$i")
    mac=$(tap_mac_for "$i")
    printf '%d %s %s %s/%s %s %s %s %s\n' \
      "$i" "$tap" "$ip_addr" "$ip_addr" "$OPVM_PREFIX_LEN" "$OPVM_GW" "$mac" "$OPVM_DNS1" "$OPVM_DNS2"
  done
} >"$OPVM_POOL_CONF"
chmod 0644 "$OPVM_POOL_CONF"

# 5. Standalone nftables sealing ruleset (/etc/nftables.d/op-vm.nft)
#    - table bridge op_vm_l2: per-TAP MAC/IP/ARP anti-spoofing + L2 IPv6 drop
#    - table inet op_vm: 100% host input drop, RFC1918/LAN/CGNAT/link-local/IPv6 drop,
#      fwmark/connmark 0x0f7a gating for fail-closed DOCKER-USER coexistence
install -d -m 0755 -o root -g root "$OPVM_NFT_DIR"
NFT_TMP=$(mktemp "${OPVM_NFT_DIR}/.op-vm.nft.XXXXXX")
trap 'rm -f "$NFT_TMP"' EXIT
{
  cat <<EOF
# Managed by operator lab/cloudhv/setup-host.sh
# Standalone, atomic, idempotent ruleset — never flushes foreign tables.

table bridge op_vm_l2
delete table bridge op_vm_l2

table bridge op_vm_l2 {
	set blocked_v4 {
		type ipv4_addr
		flags interval
		elements = {
			0.0.0.0/8,
			10.0.0.0/8,
			100.64.0.0/10,
			127.0.0.0/8,
			169.254.0.0/16,
			172.16.0.0/12,
			192.0.0.0/24,
			192.0.2.0/24,
			192.168.0.0/16,
			198.18.0.0/15,
			198.51.100.0/24,
			203.0.113.0/24,
			224.0.0.0/4,
			240.0.0.0/4
		}
	}

	set blocked_wan_v4 {
		type ipv4_addr
	}

	chain prerouting {
		type filter hook prerouting priority -200; policy accept;
		# Independent fail-closed host/LAN/RFC1918/WAN-hairpin drop at L2 (defense in depth if inet op_vm is absent).
		iifname "${OPVM_TAP_PREFIX}*" ether type ip ip daddr @blocked_v4 counter drop
		iifname "${OPVM_TAP_PREFIX}*" ether type ip ip daddr @blocked_wan_v4 counter drop
EOF
  for ((i = 0; i < OPVM_TAP_COUNT; i++)); do
    tap=$(tap_name_for "$i")
    ip_addr=$(tap_ip_for "$i")
    mac=$(tap_mac_for "$i")
    cat <<EOF
		# Slot ${i}: bind ${tap} -> MAC ${mac}, IP ${ip_addr}
		iifname "${tap}" ether saddr ${mac} ether type arp arp htype 1 arp ptype 0x0800 arp hlen 6 arp plen 4 arp operation { request, reply } arp saddr ether ${mac} arp saddr ip ${ip_addr} arp daddr ip ${OPVM_GW} counter accept
		iifname "${tap}" ether saddr ${mac} ether type ip ip saddr ${ip_addr} counter accept
		iifname "${tap}" counter drop
EOF
  done
  cat <<EOF
		# Catch-all fail-closed drop for any unbound ${OPVM_TAP_PREFIX}* port on the bridge.
		iifname "${OPVM_TAP_PREFIX}*" counter drop
	}
}

table inet op_vm
delete table inet op_vm

table inet op_vm {
	set blocked_v4 {
		type ipv4_addr
		flags interval
		elements = {
			0.0.0.0/8,
			10.0.0.0/8,
			100.64.0.0/10,
			127.0.0.0/8,
			169.254.0.0/16,
			172.16.0.0/12,
			192.0.0.0/24,
			192.0.2.0/24,
			192.168.0.0/16,
			198.18.0.0/15,
			198.51.100.0/24,
			203.0.113.0/24,
			224.0.0.0/4,
			240.0.0.0/4
		}
	}

	set blocked_wan_v4 {
		type ipv4_addr
	}

	chain input {
		type filter hook input priority filter - 10; policy accept;
		# Drop 100% of IP traffic from VMs to the host (host<->guest uses AF_VSOCK only).
		iifname "${OPVM_BRIDGE}" counter drop
	}

	chain forward {
		type filter hook forward priority filter - 10; policy accept;
		# Drop all IPv6 from or to the VM bridge.
		iifname "${OPVM_BRIDGE}" meta nfproto ipv6 counter drop
		oifname "${OPVM_BRIDGE}" meta nfproto ipv6 counter drop

		# Guest egress filtering (evaluated before Docker's priority-0 filter chain).
		iifname "${OPVM_BRIDGE}" ip saddr != ${OPVM_SUBNET} counter drop
		iifname "${OPVM_BRIDGE}" oifname "${OPVM_BRIDGE}" counter drop
		iifname "${OPVM_BRIDGE}" fib daddr type { local, broadcast, multicast, anycast } counter drop
		iifname "${OPVM_BRIDGE}" ip daddr @blocked_v4 counter drop
		iifname "${OPVM_BRIDGE}" ip daddr @blocked_wan_v4 counter drop
		iifname "${OPVM_BRIDGE}" ct state invalid counter drop
		# Mark validated egress flows; DOCKER-USER accepts ONLY marked packets (fail closed).
		iifname "${OPVM_BRIDGE}" meta mark set ${OPVM_FWMARK} ct mark set ${OPVM_FWMARK} counter accept

		# Return traffic to guests only for previously marked guest-initiated flows.
		oifname "${OPVM_BRIDGE}" ct state established,related ct mark ${OPVM_FWMARK} ip daddr ${OPVM_SUBNET} counter accept
		oifname "${OPVM_BRIDGE}" counter drop
	}

	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
		ip saddr ${OPVM_SUBNET} meta mark ${OPVM_FWMARK} oifname != "${OPVM_BRIDGE}" counter masquerade
	}
}
EOF
} >"$NFT_TMP"

nft --check -f "$NFT_TMP"
chmod 0644 "$NFT_TMP"
chown root:root "$NFT_TMP"
mv -f "$NFT_TMP" "$OPVM_NFT_FILE"
trap - EXIT
log "validated and installed ${OPVM_NFT_FILE}"

# 6. Runtime net setup and teardown scripts (invoked by op-vm-net.service)
cat >"$OPVM_NET_SETUP" <<EOF
#!/usr/bin/env bash
# Managed by operator lab/cloudhv/setup-host.sh
# Brings up isolated bridge ${OPVM_BRIDGE}, persistent TAP pool, and fail-closed nftables/DOCKER-USER rules.
set -euo pipefail

BRIDGE="${OPVM_BRIDGE}"
GW="${OPVM_GW}"
PREFIX_LEN="${OPVM_PREFIX_LEN}"
OPVM_USER="${OPVM_USER}"
POOL_CONF="${OPVM_POOL_CONF}"
NFT_FILE="${OPVM_NFT_FILE}"
FWMARK="${OPVM_FWMARK}"
DOCKER_TAG="${OPVM_DOCKER_TAG}"

# Assert ip_forward=1 without altering host-wide sysctl (fail closed if 0).
if [ "\$(cat /proc/sys/net/ipv4/ip_forward)" != "1" ]; then
  echo "op-vm-net-setup: net.ipv4.ip_forward != 1; failing closed without modifying sysctl" >&2
  exit 1
fi

# Create/configure isolated bridge
if ! ip link show "\$BRIDGE" >/dev/null 2>&1; then
  ip link add name "\$BRIDGE" type bridge stp_state 0 forward_delay 0
fi
if [ -w "/proc/sys/net/ipv6/conf/\${BRIDGE}/disable_ipv6" ]; then
  printf '1\n' > "/proc/sys/net/ipv6/conf/\${BRIDGE}/disable_ipv6"
fi
ip addr replace "\${GW}/\${PREFIX_LEN}" dev "\$BRIDGE"
ip link set "\$BRIDGE" up

# Create/configure persistent TAP pool owned by OPVM_USER with L2 port isolation
while read -r slot tap _rest; do
  [ -n "\$slot" ] || continue
  case "\$slot" in '#'*) continue ;; esac
  if ! ip link show "\$tap" >/dev/null 2>&1; then
    ip tuntap add dev "\$tap" mode tap user "\$OPVM_USER"
  fi
  if [ -w "/proc/sys/net/ipv6/conf/\${tap}/disable_ipv6" ]; then
    printf '1\n' > "/proc/sys/net/ipv6/conf/\${tap}/disable_ipv6"
  fi
  ip link set "\$tap" master "\$BRIDGE"
  bridge link set dev "\$tap" isolated on
  ip link set "\$tap" up
done < "\$POOL_CONF"

# Load standalone nftables tables FIRST (before DOCKER-USER mark-gated accepts)
nft -f "\$NFT_FILE"

# Populate public WAN IPv4 blocklist in both inet op_vm and bridge op_vm_l2
if [ -x "${OPVM_WAN_REFRESH}" ]; then
  "${OPVM_WAN_REFRESH}" || true
fi

# Coexist fail-closed with Docker's ip filter FORWARD policy drop via DOCKER-USER.
# Only packets marked by inet op_vm (${OPVM_FWMARK}) are accepted; if inet op_vm is absent,
# Docker's FORWARD policy drop wins.
if iptables -S DOCKER-USER >/dev/null 2>&1; then
  iptables -C DOCKER-USER -o "\$BRIDGE" -m conntrack --ctstate RELATED,ESTABLISHED -m connmark --mark "\$FWMARK" -m comment --comment "\$DOCKER_TAG" -j ACCEPT 2>/dev/null \
    || iptables -I DOCKER-USER 1 -o "\$BRIDGE" -m conntrack --ctstate RELATED,ESTABLISHED -m connmark --mark "\$FWMARK" -m comment --comment "\$DOCKER_TAG" -j ACCEPT
  iptables -C DOCKER-USER -i "\$BRIDGE" ! -o "\$BRIDGE" -m mark --mark "\$FWMARK" -m comment --comment "\$DOCKER_TAG" -j ACCEPT 2>/dev/null \
    || iptables -I DOCKER-USER 1 -i "\$BRIDGE" ! -o "\$BRIDGE" -m mark --mark "\$FWMARK" -m comment --comment "\$DOCKER_TAG" -j ACCEPT
fi
EOF
chmod 0755 "$OPVM_NET_SETUP"

cat >"$OPVM_NET_TEARDOWN" <<EOF
#!/usr/bin/env bash
# Managed by operator lab/cloudhv/setup-host.sh
# Fail-closed ordered teardown: remove DOCKER-USER accepts FIRST, then nft tables, then TAPs/bridge.
set -euo pipefail

BRIDGE="${OPVM_BRIDGE}"
POOL_CONF="${OPVM_POOL_CONF}"
FWMARK="${OPVM_FWMARK}"
DOCKER_TAG="${OPVM_DOCKER_TAG}"

# 1. Remove tagged DOCKER-USER rules FIRST so there is never an unsealed window.
if iptables -S DOCKER-USER >/dev/null 2>&1; then
  while iptables -D DOCKER-USER -i "\$BRIDGE" ! -o "\$BRIDGE" -m mark --mark "\$FWMARK" -m comment --comment "\$DOCKER_TAG" -j ACCEPT 2>/dev/null; do :; done
  while iptables -D DOCKER-USER -o "\$BRIDGE" -m conntrack --ctstate RELATED,ESTABLISHED -m connmark --mark "\$FWMARK" -m comment --comment "\$DOCKER_TAG" -j ACCEPT 2>/dev/null; do :; done
fi

# 2. Delete our standalone nftables tables only.
nft delete table inet op_vm 2>/dev/null || true
nft delete table bridge op_vm_l2 2>/dev/null || true

# 3. Delete pool TAPs and bridge.
if [ -f "\$POOL_CONF" ]; then
  while read -r slot tap _rest; do
    [ -n "\$slot" ] || continue
    case "\$slot" in '#'*) continue ;; esac
    ip link del "\$tap" 2>/dev/null || true
  done < "\$POOL_CONF"
fi
ip link del "\$BRIDGE" 2>/dev/null || true
EOF
chmod 0755 "$OPVM_NET_TEARDOWN"

cat >"$OPVM_WAN_REFRESH" <<'EOF'
#!/usr/bin/env bash
# Managed by operator lab/cloudhv/setup-host.sh
# Refreshes the current public WAN IPv4 in blocked_wan_v4 (both inet op_vm and bridge op_vm_l2)
# to mitigate router NAT hairpin/reflection into LAN port forwards.
set -euo pipefail

warn() {
  echo "op-vm-wan-refresh: WARNING: $*" >&2
  command -v logger >/dev/null 2>&1 && logger -t op-vm-wan-refresh -p daemon.warning "$*" || true
}

if ! command -v curl >/dev/null 2>&1; then
  warn "curl not found; cannot refresh WAN IPv4 hairpin blocklist"
  exit 0
fi

wan_ip=$(curl -4 -fsS --max-time 5 https://1.1.1.1/cdn-cgi/trace 2>/dev/null | sed -n 's/^ip=//p' || true)
if ! [[ "$wan_ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
  warn "failed to determine public WAN IPv4 from 1.1.1.1/cdn-cgi/trace; keeping existing blocked_wan_v4 set"
  exit 0
fi

if nft list set inet op_vm blocked_wan_v4 >/dev/null 2>&1; then
  nft -f - <<NFT
flush set inet op_vm blocked_wan_v4
add element inet op_vm blocked_wan_v4 { ${wan_ip} }
NFT
fi

if nft list set bridge op_vm_l2 blocked_wan_v4 >/dev/null 2>&1; then
  nft -f - <<NFT
flush set bridge op_vm_l2 blocked_wan_v4
add element bridge op_vm_l2 blocked_wan_v4 { ${wan_ip} }
NFT
fi
EOF
chmod 0755 "$OPVM_WAN_REFRESH"

# 7. Systemd units for boot persistence and periodic WAN hairpin blocklist refresh
cat >"$OPVM_SYSTEMD_UNIT" <<EOF
# Managed by operator lab/cloudhv/setup-host.sh
[Unit]
Description=Operator Cloud Hypervisor isolated bridge, TAP pool, and nftables seal
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=${OPVM_NET_SETUP}
ExecStop=${OPVM_NET_TEARDOWN}

[Install]
WantedBy=multi-user.target
EOF
chmod 0644 "$OPVM_SYSTEMD_UNIT"

cat >"$OPVM_WAN_SERVICE" <<EOF
# Managed by operator lab/cloudhv/setup-host.sh
[Unit]
Description=Refresh public WAN IPv4 in op-vm NAT hairpin blocklist
After=op-vm-net.service network-online.target
Requires=op-vm-net.service

[Service]
Type=oneshot
ExecStart=${OPVM_WAN_REFRESH}
EOF
chmod 0644 "$OPVM_WAN_SERVICE"

cat >"$OPVM_WAN_TIMER" <<EOF
# Managed by operator lab/cloudhv/setup-host.sh
[Unit]
Description=Periodic refresh of op-vm WAN IPv4 NAT hairpin blocklist

[Timer]
OnBootSec=2min
OnUnitActiveSec=10min
RandomizedDelaySec=30s
Unit=op-vm-wan-refresh.service

[Install]
WantedBy=timers.target
EOF
chmod 0644 "$OPVM_WAN_TIMER"

# 8. Write ownership marker BEFORE activating service
cat >"$OPVM_MARKER" <<EOF
# Managed by operator lab/cloudhv/setup-host.sh — do not edit manually
CREATED_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)
OPVM_USER=${OPVM_USER}
OPVM_TAP_COUNT=${OPVM_TAP_COUNT}
APPARMOR_MODE=${APPARMOR_MODE}
NFT_DIR_CREATED=${NFT_DIR_CREATED}
EOF
chmod 0644 "$OPVM_MARKER"

systemctl daemon-reload
systemctl enable op-vm-net.service >/dev/null
if systemctl is-active --quiet op-vm-net.service; then
  # Re-apply idempotently in place without tearing down live TAPs
  "$OPVM_NET_SETUP"
else
  systemctl start op-vm-net.service
fi
systemctl enable --now op-vm-wan-refresh.timer >/dev/null

log "setup complete: bridge=${OPVM_BRIDGE} (${OPVM_GW}/${OPVM_PREFIX_LEN}), taps=${OPVM_TAP_COUNT} (owner=${OPVM_USER}), apparmor=${APPARMOR_MODE}"
