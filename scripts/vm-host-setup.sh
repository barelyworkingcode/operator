#!/usr/bin/env bash
# Set up a Linux KVM host (Debian) to run op's worker VMs on Cloud Hypervisor.
# Idempotent: run it again after a change; it refuses to adopt op-vm objects it did not make.
#
# It makes, as root, everything the cloudhv engine needs and must not do itself:
#   - the account that runs op (default opvm: a system user in group kvm, with subuid/subgid for rootless buildah)
#   - the pinned, checksum-verified cloud-hypervisor and guest kernel (never the host's /boot)
#   - the isolated bridge op-vm-br0 and a pool of persistent TAPs owned by that account (op needs no CAP_NET_ADMIN)
#   - a standalone nftables seal: VMs reach the internet and the LAN, never this host or each other
#   - op-workers.slice (memory, CPU, task and IO limits) and, with --op, a sandboxed op-node.service in it
# See docs/DESIGN.md ("The cloudhv host") and docs/TROUBLESHOOTING.md.
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage: sudo scripts/vm-host-setup.sh [options]

  --user <name>           the account that runs op and owns the TAPs (default opvm, made as a system user
                          with home /var/lib/opvm); another existing account is used as it is
  --op <path>             install this op binary for the account and run it as op-node.service
  --taps <n>              TAPs in the pool, 2 to 64 (default 8); changing it needs --remove first
  --lv <vg>:<size>        put /var/lib/opvm on its own ext4 logical volume of that size in <vg> (opvm only)
  --memory-max <size>     MemoryMax of op-workers.slice (default 75% of RAM); MemoryHigh is 90% of it
  --cpu-quota <pct>       CPUQuota of op-workers.slice (default 50% of the CPUs, as 100% per CPU)
  --tasks-max <n>         TasksMax of op-workers.slice (default 8192)
  --enable-forwarding     set net.ipv4.ip_forward=1 (/etc/sysctl.d/90-op-vm.conf) when it is 0; without it, 0 is refused
  --remove                stop and remove everything this script made, except the account and its files
  --force                 with --remove: remove even while VMs run (they lose their network and are left orphaned)
  -h, --help              this text
USAGE
}

# Pinned Cloud Hypervisor release and guest kernel: the checksums are the release assets' SHA-256.
readonly CHV_VERSION="v55.0"
readonly CHV_URL="https://github.com/cloud-hypervisor/cloud-hypervisor/releases/download/v55.0/cloud-hypervisor-static"
readonly CHV_SHA256="ce7133bf535ed5a4e2a63ea1f26025445a5b1241f73ddfb81ff2fbcb2e803a59"
readonly CHR_URL="https://github.com/cloud-hypervisor/cloud-hypervisor/releases/download/v55.0/ch-remote-static"
readonly CHR_SHA256="2a77651c6a628a5a0edf9ec07b79a2996104577662489ec670ae65511f17ba69"
readonly KERNEL_TAG="ch-release-v7.2.8-20261125"
readonly KERNEL_URL="https://github.com/cloud-hypervisor/linux/releases/download/ch-release-v7.2.8-20261125/vmlinux-x86_64"
readonly KERNEL_SHA256="77690853bc1ebe56aa316e602c3b98f8cbb708c280980d90c4e4d00169ae15e4"

# Where op's cloudhv engine looks (internal/container/cloudhv): change them only together with it.
readonly CHV_BIN="/usr/local/bin/cloud-hypervisor"
readonly CHR_BIN="/usr/local/bin/ch-remote"
readonly SHARE="/usr/local/share/cloud-hypervisor"
readonly KERNEL_LINK="$SHARE/vmlinux"
readonly ETC="/etc/op-vm"
readonly POOL="$ETC/pool.conf"
readonly MARKER="$ETC/managed"

readonly BRIDGE="op-vm-br0"
readonly SUBNET="10.77.0.0/24"
readonly GW="10.77.0.1"
readonly PREFIX="24"
readonly TAP_PREFIX="op-vm-tap"
readonly MAC_PREFIX="02:77:00:00:00"
readonly FWMARK="0x0f7a"
readonly DOCKER_TAG="op-vm-fwd"

readonly NFT_FILE="/etc/nftables.d/op-vm.nft"
readonly NET_UP="/usr/local/sbin/op-vm-net-up"
readonly NET_DOWN="/usr/local/sbin/op-vm-net-down"
readonly WAN_REFRESH="/usr/local/sbin/op-vm-wan-refresh"
readonly UNIT_DIR="/etc/systemd/system"
readonly NM_CONF="/etc/NetworkManager/conf.d/90-op-vm-unmanaged.conf"
readonly APPARMOR_PROFILE="/etc/apparmor.d/op-buildah-userns"
readonly SYSCTL_CONF="/etc/sysctl.d/90-op-vm.conf"
readonly SERVICE_HOME="/var/lib/opvm"

die() { echo "vm-host-setup: $*" >&2; exit 1; }
log() { echo "vm-host-setup: $*"; }

user="opvm"
op_src=""
taps=8
lv=""
lv_vg=""
lv_size=""
memory_max=""
cpu_quota=""
tasks_max=8192
forwarding=0
remove=0
force=0
while [ $# -gt 0 ]; do
  case "$1" in
    --user) [ $# -ge 2 ] || die "--user needs a name"; user=$2; shift 2 ;;
    --op) [ $# -ge 2 ] || die "--op needs a path"; op_src=$2; shift 2 ;;
    --taps) [ $# -ge 2 ] || die "--taps needs a number"; taps=$2; shift 2 ;;
    --lv) [ $# -ge 2 ] || die "--lv needs <vg>:<size>"; lv=$2; shift 2 ;;
    --memory-max) [ $# -ge 2 ] || die "--memory-max needs a size"; memory_max=$2; shift 2 ;;
    --cpu-quota) [ $# -ge 2 ] || die "--cpu-quota needs a percentage"; cpu_quota=$2; shift 2 ;;
    --tasks-max) [ $# -ge 2 ] || die "--tasks-max needs a number"; tasks_max=$2; shift 2 ;;
    --enable-forwarding) forwarding=1; shift ;;
    --remove) remove=1; shift ;;
    --force) force=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "unknown argument: $1" ;;
  esac
done

tap_name() { printf '%s%d' "$TAP_PREFIX" "$1"; }
tap_ip() { printf '10.77.0.%d' "$((10 + $1))"; }
tap_mac() { printf '%s:%02x' "$MAC_PREFIX" "$((10 + $1))"; }

# marker_get prints one KEY=value of the marker, or nothing.
marker_get() { [ -f "$MARKER" ] && sed -n "s/^$1=//p" "$MARKER" | head -n 1; return 0; }

preflight() {
  [ "$(id -u)" -eq 0 ] || die "run it as root: sudo $0"
  [ "$(uname -s)" = Linux ] || die "a Linux KVM host is needed"
  [ "$(uname -m)" = x86_64 ] || die "the pinned cloud-hypervisor and kernel are x86_64; this host is $(uname -m)"
  [ -c /dev/kvm ] || die "/dev/kvm is missing: enable virtualisation in the firmware and load kvm_intel or kvm_amd"
  local cmd
  for cmd in curl sha256sum ip bridge nft systemctl buildah mke2fs newuidmap useradd usermod getent git; do
    command -v "$cmd" >/dev/null 2>&1 || die "$cmd is missing (Debian: apt install curl iproute2 nftables buildah e2fsprogs uidmap git)"
  done
  case "$taps" in ''|*[!0-9]*) die "--taps must be a number, not '$taps'" ;; esac
  if [ "$taps" -lt 2 ] || [ "$taps" -gt 64 ]; then die "--taps must be between 2 and 64"; fi
  case "$tasks_max" in ''|*[!0-9]*) die "--tasks-max must be a number" ;; esac
  [ "$user" != root ] || die "--user must not be root"
  if [ -n "$lv" ]; then
    lv_vg=${lv%%:*}
    lv_size=${lv#*:}
    [[ "$lv" == *:* && "$lv_vg" =~ ^[A-Za-z0-9._+-]+$ && "$lv_size" =~ ^[0-9]+[KMGTkmgt]?$ ]] || die "--lv takes <vg>:<size>, such as vg0:200G"
  fi
  local prev
  prev=$(marker_get TAPS)
  [ -z "$prev" ] || [ "$prev" = "$taps" ] || die "the pool has $prev TAPs; to change it, run --remove first"
  prev=$(marker_get USER)
  [ -z "$prev" ] || [ "$prev" = "$user" ] || die "the TAPs belong to $prev; to change it, run --remove first"
}

# refuse_foreign stops a first run that would take over op-vm objects someone else made.
refuse_foreign() {
  [ -f "$MARKER" ] && return 0
  local found=() i f
  ip link show "$BRIDGE" >/dev/null 2>&1 && found+=("link $BRIDGE")
  for ((i = 0; i < taps; i++)); do
    ip link show "$(tap_name "$i")" >/dev/null 2>&1 && found+=("link $(tap_name "$i")")
  done
  for f in "$POOL" "$NFT_FILE" "$NET_UP" "$NET_DOWN" "$UNIT_DIR/op-vm-net.service" "$UNIT_DIR/op-node.service" "$UNIT_DIR/op-workers.slice"; do
    [ -e "$f" ] && found+=("file $f")
  done
  nft list table inet op_vm >/dev/null 2>&1 && found+=("nft table inet op_vm")
  nft list table bridge op_vm_l2 >/dev/null 2>&1 && found+=("nft table bridge op_vm_l2")
  if [ -n "$lv" ] && [ -e "/dev/$lv_vg/opvm" ]; then
    found+=("logical volume /dev/$lv_vg/opvm")
  fi
  [ "${#found[@]}" -eq 0 ] || die "these exist and this script did not make them (no $MARKER): ${found[*]}"
  if ip -4 route show | grep -v "dev $BRIDGE " | grep -qE '^10\.77\.0\.'; then
    die "$SUBNET is routed on another interface already"
  fi
}

check_forwarding() {
  [ "$(cat /proc/sys/net/ipv4/ip_forward)" = 1 ] && return 0
  [ "$forwarding" -eq 1 ] || die "net.ipv4.ip_forward is 0, so VMs would have no internet; pass --enable-forwarding to set it (the nftables seal limits what is forwarded from $BRIDGE only)"
  printf '# Made by scripts/vm-host-setup.sh: op worker VMs reach the internet through NAT.\nnet.ipv4.ip_forward = 1\n' >"$SYSCTL_CONF"
  sysctl -q -p "$SYSCTL_CONF"
  log "set net.ipv4.ip_forward=1 in $SYSCTL_CONF"
}

# home_of prints the account's home folder.
home_of() { getent passwd "$1" | cut -d: -f6; }

make_account() {
  if ! id "$user" >/dev/null 2>&1; then
    [ "$user" = opvm ] || die "account $user does not exist; only opvm is made by this script"
    useradd --system --user-group --home-dir "$SERVICE_HOME" --shell /usr/sbin/nologin --comment "op worker VMs" opvm
    log "made system user opvm"
  fi
  if [ -n "$op_src" ] && [ "$(home_of "$user")" != "$SERVICE_HOME" ]; then
    die "--op runs op as a service of opvm (home $SERVICE_HOME) only: the sandbox hides any home under /home"
  fi
  id -nG "$user" | tr ' ' '\n' | grep -qx kvm || { usermod -aG kvm "$user"; log "added $user to group kvm"; }
  local f start
  for f in /etc/subuid /etc/subgid; do
    touch "$f"
    grep -q "^$user:" "$f" && continue
    # The next free 65536-wide range after every range already given out, from 100000.
    start=$(awk -F: 'BEGIN { e = 100000 } { if ($2 + $3 > e) e = $2 + $3 } END { print int((e + 65535) / 65536) * 65536 }' "$f")
    if [ "$f" = /etc/subuid ]; then
      usermod --add-subuids "$start-$((start + 65535))" "$user"
    else
      usermod --add-subgids "$start-$((start + 65535))" "$user"
    fi
    log "gave $user ${f#/etc/} $start-$((start + 65535)) for rootless buildah"
  done
}

# check_volume refuses an --lv run before anything is made: another account, no lvcreate, or files in
# /var/lib/opvm that a mount would hide.
# make_volume puts /var/lib/opvm on its own ext4 logical volume. It formats only a volume it has just made, writes
# fstab only for an ext4 volume with a UUID, never mounts over files, and gives the mounted folder to the account.
check_volume() {
  [ -n "$lv" ] || return 0
  if id "$user" >/dev/null 2>&1; then
    [ "$(home_of "$user")" = "$SERVICE_HOME" ] || die "--lv is for the opvm account, whose home is $SERVICE_HOME"
  else
    [ "$user" = opvm ] || die "--lv is for the opvm account, whose home is $SERVICE_HOME"
  fi
  mountpoint -q "$SERVICE_HOME" && return 0
  command -v lvcreate >/dev/null 2>&1 || die "lvcreate is missing (apt install lvm2)"
  if [ -d "$SERVICE_HOME" ] && [ -n "$(ls -A "$SERVICE_HOME")" ]; then
    die "$SERVICE_HOME holds files; a mount would hide them: move them away, or leave out --lv"
  fi
}

make_volume() {
  [ -n "$lv" ] || return 0
  if mountpoint -q "$SERVICE_HOME"; then
    log "$SERVICE_HOME is mounted already; --lv left it"
    return 0
  fi
  local dev="/dev/$lv_vg/opvm" made=0 uuid
  if [ ! -e "$dev" ]; then
    lvcreate -q -y -L "$lv_size" -n opvm "$lv_vg"
    made=1
    log "made logical volume $dev ($lv_size)"
  fi
  if [ "$made" -eq 1 ]; then
    mkfs.ext4 -q -L opvm "$dev"
  fi
  [ "$(blkid -s TYPE -o value "$dev" 2>/dev/null)" = ext4 ] || die "$dev is not ext4; it was not made by this script, so it is left as it is"
  uuid=$(blkid -s UUID -o value "$dev" 2>/dev/null)
  [ -n "$uuid" ] || die "$dev has no filesystem UUID"
  grep -q "^UUID=$uuid " /etc/fstab || echo "UUID=$uuid $SERVICE_HOME ext4 defaults,nodev,nosuid 0 2" >>/etc/fstab
  mkdir -p "$SERVICE_HOME"
  mount "$SERVICE_HOME"
  chown "$user:$user" "$SERVICE_HOME"
  chmod 0750 "$SERVICE_HOME"
  log "mounted $dev on $SERVICE_HOME (size-capped), owned by $user"
}

# fetch installs url at dest when dest is not already the file with that SHA-256.
fetch() {
  local url=$1 sum=$2 dest=$3 mode=$4 tmp
  if [ -f "$dest" ] && [ "$(sha256sum "$dest" | cut -d' ' -f1)" = "$sum" ]; then
    chmod "$mode" "$dest"
    return 0
  fi
  mkdir -p "$(dirname "$dest")"
  tmp=$(mktemp "$dest.XXXXXX")
  if ! curl -fsSL --proto '=https' --tlsv1.2 -o "$tmp" "$url"; then
    rm -f "$tmp"
    die "cannot download $url"
  fi
  if [ "$(sha256sum "$tmp" | cut -d' ' -f1)" != "$sum" ]; then
    rm -f "$tmp"
    die "$url does not have the pinned SHA-256 $sum"
  fi
  chmod "$mode" "$tmp"
  mv -f "$tmp" "$dest"
  log "installed $dest (SHA-256 verified)"
}

install_vmm() {
  fetch "$CHV_URL" "$CHV_SHA256" "$CHV_BIN" 0755
  fetch "$CHR_URL" "$CHR_SHA256" "$CHR_BIN" 0755
  fetch "$KERNEL_URL" "$KERNEL_SHA256" "$SHARE/vmlinux-$KERNEL_TAG" 0644
  ln -sfn "vmlinux-$KERNEL_TAG" "$KERNEL_LINK"
  "$CHV_BIN" --version | grep -q "$CHV_VERSION" || die "$CHV_BIN is not $CHV_VERSION"
}

# allow_buildah loads a buildah-only AppArmor profile where the kernel forbids unprivileged user namespaces
# (Ubuntu); the restriction itself stays. Debian has no such restriction and needs nothing.
allow_buildah() {
  local knob=/proc/sys/kernel/apparmor_restrict_unprivileged_userns
  [ -r "$knob" ] && [ "$(cat "$knob")" = 1 ] || return 0
  if command -v aa-status >/dev/null 2>&1 && aa-status 2>/dev/null | grep -Eq '^[[:space:]]+buildah$'; then
    return 0
  fi
  command -v apparmor_parser >/dev/null 2>&1 || die "apparmor_parser is missing: rootless buildah needs a profile on this kernel"
  cat >"$APPARMOR_PROFILE" <<'EOF'
# Made by scripts/vm-host-setup.sh: rootless buildah may make user namespaces; nothing else may.
abi <abi/4.0>,
include <tunables/global>

profile op-buildah-userns /usr/bin/buildah flags=(unconfined) {
  userns,
}
EOF
  apparmor_parser -r "$APPARMOR_PROFILE"
  log "loaded the buildah-only AppArmor profile $APPARMOR_PROFILE"
}

# host_dns prints the host's own two IPv4 nameservers, so VMs resolve LAN names. A loopback stub or an address of
# this host is skipped (the seal keeps VMs off the host); with none left, the public 1.1.1.1 and 9.9.9.9.
host_dns() {
  local f=/etc/resolv.conf local_ips
  [ ! -f /run/systemd/resolve/resolv.conf ] || f=/run/systemd/resolve/resolv.conf
  local_ips=$(ip -4 -o addr show | awk '{ split($4, a, "/"); print a[1] }')
  set -- $(awk -v own="$local_ips" 'BEGIN { n = split(own, o, "\n"); for (i = 1; i <= n; i++) skip[o[i]] = 1 }
    $1 == "nameserver" && $2 ~ /^[0-9.]+$/ && $2 !~ /^127\./ && !($2 in skip) { print $2 }' "$f" | head -n 2)
  case $# in
    0) echo "1.1.1.1 9.9.9.9" ;;
    1) echo "$1 $1" ;;
    *) echo "$1 $2" ;;
  esac
}

write_pool() {
  local dns1 dns2
  read -r dns1 dns2 < <(host_dns)
  install -d -m 0755 "$ETC"
  {
    echo "# Made by scripts/vm-host-setup.sh; op's cloudhv engine reads it. Columns: SLOT TAP IP IP/PREFIX GW MAC DNS1 DNS2"
    local i
    for ((i = 0; i < taps; i++)); do
      printf '%d %s %s %s/%s %s %s %s %s\n' "$i" "$(tap_name "$i")" "$(tap_ip "$i")" "$(tap_ip "$i")" "$PREFIX" "$GW" "$(tap_mac "$i")" "$dns1" "$dns2"
    done
  } >"$POOL"
  chmod 0644 "$POOL"
}

# blocked_set prints the IPv4 ranges a VM may never reach: loopback, link-local, multicast and reserved space.
# The LAN and the mesh are reachable; this host is not (chain input and the fib local drop).
blocked_set() {
  cat <<'EOF'
	set blocked_v4 {
		type ipv4_addr
		flags interval
		elements = { 0.0.0.0/8, 127.0.0.0/8, 169.254.0.0/16, 192.0.0.0/24, 192.0.2.0/24, 198.18.0.0/15,
			198.51.100.0/24, 203.0.113.0/24, 224.0.0.0/4, 240.0.0.0/4 }
	}

	set blocked_wan_v4 {
		type ipv4_addr
	}
EOF
}

# write_nft writes the seal: two tables. bridge op_vm_l2 binds each TAP to its MAC and IP (no spoofing) and drops
# reserved destinations at L2; inet op_vm drops all VM traffic to the host, all IPv6, VM to VM and reserved
# destinations, and NATs the rest (internet and LAN).
write_nft() {
  local tmp i
  install -d -m 0755 "$(dirname "$NFT_FILE")"
  tmp=$(mktemp "$NFT_FILE.XXXXXX")
  {
    printf '# Made by scripts/vm-host-setup.sh. Loaded by op-vm-net.service; touches no other table.\n\n'
    printf 'table bridge op_vm_l2\ndelete table bridge op_vm_l2\n\ntable bridge op_vm_l2 {\n'
    blocked_set
    printf '\n\tchain prerouting {\n\t\ttype filter hook prerouting priority -200; policy accept;\n'
    printf '\t\tiifname "%s*" ether type ip ip daddr @blocked_v4 counter drop\n' "$TAP_PREFIX"
    printf '\t\tiifname "%s*" ether type ip ip daddr @blocked_wan_v4 counter drop\n' "$TAP_PREFIX"
    for ((i = 0; i < taps; i++)); do
      printf '\t\tiifname "%s" ether saddr %s ether type arp arp htype 1 arp ptype 0x0800 arp hlen 6 arp plen 4 arp operation { request, reply } arp saddr ether %s arp saddr ip %s arp daddr ip %s counter accept\n' \
        "$(tap_name "$i")" "$(tap_mac "$i")" "$(tap_mac "$i")" "$(tap_ip "$i")" "$GW"
      printf '\t\tiifname "%s" ether saddr %s ether type ip ip saddr %s counter accept\n' "$(tap_name "$i")" "$(tap_mac "$i")" "$(tap_ip "$i")"
      printf '\t\tiifname "%s" counter drop\n' "$(tap_name "$i")"
    done
    printf '\t\tiifname "%s*" counter drop\n\t}\n}\n\n' "$TAP_PREFIX"
    printf 'table inet op_vm\ndelete table inet op_vm\n\ntable inet op_vm {\n'
    blocked_set
    cat <<EOF

	chain input {
		type filter hook input priority filter - 10; policy accept;
		iifname "$BRIDGE" counter drop
	}

	chain forward {
		type filter hook forward priority filter - 10; policy accept;
		iifname "$BRIDGE" meta nfproto ipv6 counter drop
		oifname "$BRIDGE" meta nfproto ipv6 counter drop
		iifname "$BRIDGE" ip saddr != $SUBNET counter drop
		iifname "$BRIDGE" oifname "$BRIDGE" counter drop
		iifname "$BRIDGE" fib daddr type { local, broadcast, multicast, anycast } counter drop
		iifname "$BRIDGE" ip daddr @blocked_v4 counter drop
		iifname "$BRIDGE" ip daddr @blocked_wan_v4 counter drop
		iifname "$BRIDGE" ct state invalid counter drop
		iifname "$BRIDGE" meta mark set $FWMARK ct mark set $FWMARK counter accept
		oifname "$BRIDGE" ct state established,related ct mark $FWMARK ip daddr $SUBNET counter accept
		oifname "$BRIDGE" counter drop
	}

	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
		ip saddr $SUBNET meta mark $FWMARK oifname != "$BRIDGE" counter masquerade
	}
}
EOF
  } >"$tmp"
  nft --check -f "$tmp" || { rm -f "$tmp"; die "nft refused the ruleset"; }
  chmod 0644 "$tmp"
  mv -f "$tmp" "$NFT_FILE"
}

# write_net_scripts writes what op-vm-net.service runs: bring the bridge, the TAPs and the seal up, and down.
write_net_scripts() {
  cat >"$NET_UP" <<EOF
#!/usr/bin/env bash
# Made by scripts/vm-host-setup.sh: the bridge, the TAPs owned by $user, and the nftables seal, in that order.
set -euo pipefail
[ "\$(cat /proc/sys/net/ipv4/ip_forward)" = 1 ] || { echo "op-vm-net-up: net.ipv4.ip_forward is 0" >&2; exit 1; }
nft -f "$NFT_FILE"
ip link show "$BRIDGE" >/dev/null 2>&1 || ip link add name "$BRIDGE" type bridge stp_state 0 forward_delay 0
[ ! -w /proc/sys/net/ipv6/conf/$BRIDGE/disable_ipv6 ] || echo 1 >/proc/sys/net/ipv6/conf/$BRIDGE/disable_ipv6
ip addr replace "$GW/$PREFIX" dev "$BRIDGE"
ip link set "$BRIDGE" up
while read -r slot tap _; do
  case "\$slot" in ''|'#'*) continue ;; esac
  ip link show "\$tap" >/dev/null 2>&1 || ip tuntap add dev "\$tap" mode tap user "$user"
  [ ! -w "/proc/sys/net/ipv6/conf/\$tap/disable_ipv6" ] || echo 1 >"/proc/sys/net/ipv6/conf/\$tap/disable_ipv6"
  ip link set "\$tap" master "$BRIDGE"
  bridge link set dev "\$tap" isolated on
  ip link set "\$tap" up
done <"$POOL"
"$WAN_REFRESH" || true
# Where Docker's FORWARD policy is drop, let through only what the seal marked: without the seal, nothing passes.
if iptables -S DOCKER-USER >/dev/null 2>&1; then
  iptables -C DOCKER-USER -i "$BRIDGE" ! -o "$BRIDGE" -m mark --mark $FWMARK -m comment --comment $DOCKER_TAG -j ACCEPT 2>/dev/null ||
    iptables -I DOCKER-USER 1 -i "$BRIDGE" ! -o "$BRIDGE" -m mark --mark $FWMARK -m comment --comment $DOCKER_TAG -j ACCEPT
  iptables -C DOCKER-USER -o "$BRIDGE" -m conntrack --ctstate RELATED,ESTABLISHED -m connmark --mark $FWMARK -m comment --comment $DOCKER_TAG -j ACCEPT 2>/dev/null ||
    iptables -I DOCKER-USER 1 -o "$BRIDGE" -m conntrack --ctstate RELATED,ESTABLISHED -m connmark --mark $FWMARK -m comment --comment $DOCKER_TAG -j ACCEPT
fi
EOF
  cat >"$NET_DOWN" <<EOF
#!/usr/bin/env bash
# Made by scripts/vm-host-setup.sh: Docker accepts first, then the TAPs and the bridge, then the seal, so nothing is ever forwarded unsealed.
set -uo pipefail
if iptables -S DOCKER-USER >/dev/null 2>&1; then
  while iptables -D DOCKER-USER -i "$BRIDGE" ! -o "$BRIDGE" -m mark --mark $FWMARK -m comment --comment $DOCKER_TAG -j ACCEPT 2>/dev/null; do :; done
  while iptables -D DOCKER-USER -o "$BRIDGE" -m conntrack --ctstate RELATED,ESTABLISHED -m connmark --mark $FWMARK -m comment --comment $DOCKER_TAG -j ACCEPT 2>/dev/null; do :; done
fi
if [ -f "$POOL" ]; then
  while read -r slot tap _; do
    case "\$slot" in ''|'#'*) continue ;; esac
    ip link del "\$tap" 2>/dev/null || true
  done <"$POOL"
fi
ip link del "$BRIDGE" 2>/dev/null || true
nft delete table inet op_vm 2>/dev/null || true
nft delete table bridge op_vm_l2 2>/dev/null || true
EOF
  cat >"$WAN_REFRESH" <<'EOF'
#!/usr/bin/env bash
# Made by scripts/vm-host-setup.sh: put this site's public IPv4 in blocked_wan_v4, so a VM cannot come back in
# through the router's port forwards (NAT hairpin). A failed lookup keeps the last address.
set -uo pipefail
ip=$(curl -4 -fsS --max-time 5 https://1.1.1.1/cdn-cgi/trace 2>/dev/null | sed -n 's/^ip=//p')
[[ "$ip" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || { logger -t op-vm-wan-refresh "no public IPv4 found; keeping the set"; exit 0; }
for t in "inet op_vm" "bridge op_vm_l2"; do
  nft list set $t blocked_wan_v4 >/dev/null 2>&1 || continue
  printf 'flush set %s blocked_wan_v4\nadd element %s blocked_wan_v4 { %s }\n' "$t" "$t" "$ip" | nft -f -
done
EOF
  chmod 0755 "$NET_UP" "$NET_DOWN" "$WAN_REFRESH"
}

# slice_defaults fills the limits not given: 75% of RAM and half the CPUs.
slice_defaults() {
  if [ -z "$memory_max" ]; then
    memory_max="$(awk '/^MemTotal:/ { printf "%dM", $2 * 3 / 4 / 1024 }' /proc/meminfo)"
  fi
  if [ -z "$cpu_quota" ]; then
    cpu_quota="$(( $(nproc) * 50 ))%"
  fi
}

# memory_high is 90% of a MemoryMax given as a percentage or as bytes with an optional K, M, G or T, in MiB.
memory_high() {
  local m=$1
  if [[ "$m" =~ ^([0-9]+)%$ ]]; then
    echo "$(( BASH_REMATCH[1] * 9 / 10 ))%"
    return
  fi
  [[ "$m" =~ ^([0-9]+)([KMGT]?)$ ]] || die "--memory-max takes a size such as 16G or 12288M, or a percentage such as 75%"
  local n=${BASH_REMATCH[1]} shift=0
  case "${BASH_REMATCH[2]}" in K) shift=10 ;; M) shift=20 ;; G) shift=30 ;; T) shift=40 ;; esac
  echo "$(( (n << shift) * 9 / 10 >> 20 ))M"
}

write_units() {
  local home
  home=$(home_of "$user")
  cat >"$UNIT_DIR/op-vm-net.service" <<EOF
# Made by scripts/vm-host-setup.sh
[Unit]
Description=op worker VMs: bridge $BRIDGE, TAP pool and nftables seal
# After nftables.service: its "flush ruleset" at boot would wipe a seal loaded before it, and a reload of it
# loads the seal again.
After=network-online.target nftables.service docker.service
Wants=network-online.target
Before=op-node.service
ReloadPropagatedFrom=nftables.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=$NET_UP
ExecReload=$NET_UP
ExecStop=$NET_DOWN

[Install]
WantedBy=multi-user.target
EOF
  cat >"$UNIT_DIR/op-vm-wan-refresh.service" <<EOF
# Made by scripts/vm-host-setup.sh
[Unit]
Description=op worker VMs: refresh the public IPv4 the seal blocks
After=op-vm-net.service
Requisite=op-vm-net.service

[Service]
Type=oneshot
ExecStart=$WAN_REFRESH
EOF
  cat >"$UNIT_DIR/op-vm-wan-refresh.timer" <<'EOF'
# Made by scripts/vm-host-setup.sh
[Unit]
Description=op worker VMs: refresh the public IPv4 the seal blocks, every 10 minutes

[Timer]
OnBootSec=2min
OnUnitActiveSec=10min

[Install]
WantedBy=timers.target
EOF
  local high
  high=$(memory_high "$memory_max")
  cat >"$UNIT_DIR/op-workers.slice" <<EOF
# Made by scripts/vm-host-setup.sh: everything op-node.service runs, its VMMs included, shares these limits,
# so worker VMs cannot starve the host's own guests (qemu.slice) or the host.
[Unit]
Description=op node and its worker VMs

[Slice]
MemoryHigh=$high
MemoryMax=$memory_max
CPUQuota=$cpu_quota
TasksMax=$tasks_max
IOWeight=10
EOF
  [ -n "$op_src" ] || return 0
  cat >"$UNIT_DIR/op-node.service" <<EOF
# Made by scripts/vm-host-setup.sh: op's node as $user, sandboxed. Its VMMs are its children in its cgroup:
# they share the slice's limits and end with the unit, so no VM outlives the node.
[Unit]
Description=op node (Cloud Hypervisor worker VMs)
After=network-online.target nftables.service op-vm-net.service
Wants=network-online.target
Requires=op-vm-net.service

[Service]
Type=notify
NotifyAccess=all
User=$user
Group=$user
SupplementaryGroups=kvm
Slice=op-workers.slice
Environment=HOME=$home
Environment=PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
WorkingDirectory=$home
ExecStart=$home/.op/bin/op node up --foreground
Restart=on-failure
TimeoutStopSec=60
UMask=0077
NoNewPrivileges=no
CapabilityBoundingSet=CAP_SETUID CAP_SETGID CAP_SYS_ADMIN CAP_DAC_OVERRIDE
AmbientCapabilities=
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=$home
PrivateTmp=yes
InaccessiblePaths=-/etc/pve -/var/lib/pve-cluster -/var/lib/vz -/root
DevicePolicy=closed
DeviceAllow=/dev/kvm rw
DeviceAllow=/dev/net/tun rw
ProtectKernelModules=yes
ProtectControlGroups=yes
ProtectClock=yes
RestrictRealtime=yes
LockPersonality=yes

[Install]
WantedBy=multi-user.target
EOF
}

# install_op puts op in the account's state folder and seeds a vm node: workers in VMs.
install_op() {
  [ -n "$op_src" ] || return 0
  [ -f "$op_src" ] || die "no op binary at $op_src"
  local home state
  home=$(home_of "$user")
  state="$home/.op"
  install -d -m 0750 -o "$user" -g "$user" "$home"
  install -d -m 0700 -o "$user" -g "$user" "$state" "$state/bin" "$state/node"
  install -m 0755 -o "$user" -g "$user" "$op_src" "$state/bin/op.new"
  mv -f "$state/bin/op.new" "$state/bin/op"
  if [ ! -e "$state/hosts.json" ]; then
    printf '{"hosts":[{"name":"local","kind":"local","isolation":{"minimum":"vm","offers":{"vm":"cloudhv"}}}]}\n' >"$state/hosts.json"
    chown "$user:$user" "$state/hosts.json"
    chmod 0600 "$state/hosts.json"
  fi
  grep -q '"vm"' "$state/hosts.json" || log "warning: $state/hosts.json does not record vm isolation; left as it is"
}

nm_unmanaged() {
  [ -d "$(dirname "$NM_CONF")" ] || return 0
  printf '# Made by scripts/vm-host-setup.sh\n[keyfile]\nunmanaged-devices+=interface-name:%s;interface-name:%s*\n' "$BRIDGE" "$TAP_PREFIX" >"$NM_CONF"
  if command -v nmcli >/dev/null 2>&1 && systemctl is-active --quiet NetworkManager; then
    nmcli general reload conf
  fi
}

start_units() {
  systemctl daemon-reload
  systemctl enable --quiet op-vm-net.service op-vm-wan-refresh.timer
  if systemctl is-active --quiet op-vm-net.service; then
    "$NET_UP"
  else
    systemctl start op-vm-net.service
  fi
  systemctl start op-vm-wan-refresh.timer
  if [ -n "$op_src" ]; then
    systemctl enable --quiet op-node.service
    systemctl restart op-node.service
  fi
}

# write_marker records, before anything is made, that this script owns what it makes: a run that stops half way
# is picked up by the next one instead of refused as foreign.
write_marker() {
  install -d -m 0755 "$ETC"
  printf 'USER=%s\nTAPS=%s\nMADE=%s\n' "$user" "$taps" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$MARKER"
  # With op-node.service, op launches this account's VMs only from inside its slice (cloudhv/launch.go).
  if [ -n "$op_src" ] || [ -f "$UNIT_DIR/op-node.service" ]; then
    echo "SLICE=op-workers.slice" >>"$MARKER"
  fi
}

remove_all() {
  [ "$(id -u)" -eq 0 ] || die "run it as root: sudo $0 --remove"
  [ -f "$MARKER" ] || die "nothing to remove: $MARKER is missing"
  local vmms
  # By the program in argv[0]: the kernel cuts a process name at 15 characters, and cloud-hypervisor is 16.
  vmms=$(ps -eo pid=,user=,args= | awk '$3 ~ /(^|\/)cloud-hypervisor$/ { printf " %s (%s)", $1, $2 }')
  if [ -n "$vmms" ] && [ "$force" -eq 0 ]; then
    die "VMs run (VMM pids:$vmms): removing the network under them would leave them orphaned; stop the workers first, or pass --force"
  fi
  systemctl disable --now --quiet op-node.service op-vm-wan-refresh.timer 2>/dev/null || true
  systemctl disable --now --quiet op-vm-net.service 2>/dev/null || true
  [ ! -x "$NET_DOWN" ] || "$NET_DOWN"
  rm -f "$UNIT_DIR/op-node.service" "$UNIT_DIR/op-workers.slice" "$UNIT_DIR/op-vm-net.service" \
    "$UNIT_DIR/op-vm-wan-refresh.service" "$UNIT_DIR/op-vm-wan-refresh.timer" \
    "$NET_UP" "$NET_DOWN" "$WAN_REFRESH" "$NFT_FILE" "$NM_CONF" "$POOL" "$MARKER"
  systemctl daemon-reload
  log "removed the units, the network, the seal and the pool; the account, its files, the binaries and the kernel stay"
}

main() {
  if [ "$remove" -eq 1 ]; then
    remove_all
    return
  fi
  preflight
  refuse_foreign
  check_forwarding
  check_volume
  # Every refusal is above: the marker is written only when the run will make something.
  write_marker
  make_account
  make_volume
  install_vmm
  allow_buildah
  write_pool
  write_nft
  write_net_scripts
  slice_defaults
  install_op
  write_units
  nm_unmanaged
  start_units
  log "done: $BRIDGE with $taps TAPs owned by $user, seal $NFT_FILE, op-workers.slice (MemoryMax $memory_max, CPUQuota $cpu_quota)"
  if [ -n "$op_src" ]; then
    log "build the worker image from the chief: op template build worker (on the chief)"
  fi
  log "then check: sudo scripts/vm-host-verify.sh"
}

main
