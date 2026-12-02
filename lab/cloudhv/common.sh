#!/usr/bin/env bash
# Shared constants and helpers for operator Cloud Hypervisor host setup (lab/cloudhv).
# Sourced by setup-host.sh, rollback-host.sh, build-rootfs.sh, and verify.sh.

# Pinned Cloud Hypervisor v55.0 release assets (GitHub release asset SHA-256 digests)
CHV_VERSION="v55.0"
CHV_RELEASE_URL="https://github.com/cloud-hypervisor/cloud-hypervisor/releases/tag/v55.0"
CHV_BIN_URL="https://github.com/cloud-hypervisor/cloud-hypervisor/releases/download/v55.0/cloud-hypervisor-static"
CHV_BIN_SHA256="ce7133bf535ed5a4e2a63ea1f26025445a5b1241f73ddfb81ff2fbcb2e803a59"
CH_REMOTE_URL="https://github.com/cloud-hypervisor/cloud-hypervisor/releases/download/v55.0/ch-remote-static"
CH_REMOTE_SHA256="2a77651c6a628a5a0edf9ec07b79a2996104577662489ec670ae65511f17ba69"

# Pinned official Cloud Hypervisor Linux guest kernel (independent of host /boot/vmlinuz-*)
VMLINUX_TAG="ch-release-v7.2.8-20261125"
VMLINUX_PUBLISHED="2026-11-25T13:58:17Z"
VMLINUX_RELEASE_URL="https://github.com/cloud-hypervisor/linux/releases/tag/ch-release-v7.2.8-20261125"
VMLINUX_URL="https://github.com/cloud-hypervisor/linux/releases/download/ch-release-v7.2.8-20261125/vmlinux-x86_64"
VMLINUX_SHA256="77690853bc1ebe56aa316e602c3b98f8cbb708c280980d90c4e4d00169ae15e4"

# Install paths
CHV_BIN_PATH="/usr/local/bin/cloud-hypervisor"
CH_REMOTE_PATH="/usr/local/bin/ch-remote"
CHV_SHARE_DIR="/usr/local/share/cloud-hypervisor"
VMLINUX_VERSIONED_PATH="${CHV_SHARE_DIR}/vmlinux-${VMLINUX_TAG}"
VMLINUX_LINK_PATH="${CHV_SHARE_DIR}/vmlinux"
CHV_MANIFEST_PATH="${CHV_SHARE_DIR}/MANIFEST"

# Managed system objects (strictly op-vm-* / op-buildah-userns scoped)
OPVM_ETC_DIR="/etc/op-vm"
OPVM_MARKER="${OPVM_ETC_DIR}/managed.marker"
OPVM_POOL_CONF="${OPVM_ETC_DIR}/pool.conf"
OPVM_NET_SETUP="/usr/local/sbin/op-vm-net-setup"
OPVM_NET_TEARDOWN="/usr/local/sbin/op-vm-net-teardown"
OPVM_WAN_REFRESH="/usr/local/sbin/op-vm-wan-refresh"
OPVM_NFT_DIR="/etc/nftables.d"
OPVM_NFT_FILE="${OPVM_NFT_DIR}/op-vm.nft"
OPVM_SYSTEMD_UNIT="/etc/systemd/system/op-vm-net.service"
OPVM_WAN_SERVICE="/etc/systemd/system/op-vm-wan-refresh.service"
OPVM_WAN_TIMER="/etc/systemd/system/op-vm-wan-refresh.timer"
OPVM_NM_CONF="/etc/NetworkManager/conf.d/90-op-vm-unmanaged.conf"
OPVM_APPARMOR_DISTRO="/etc/apparmor.d/buildah"
OPVM_APPARMOR_MANAGED="/etc/apparmor.d/op-buildah-userns"

# Isolated bridge & persistent TAP pool configuration
OPVM_BRIDGE="op-vm-br0"
OPVM_SUBNET="10.77.0.0/24"
OPVM_GW="10.77.0.1"
OPVM_PREFIX_LEN="24"
OPVM_NETMASK="255.255.255.0"
OPVM_TAP_PREFIX="op-vm-tap"
OPVM_TAP_COUNT="${OPVM_TAP_COUNT:-8}"
OPVM_IP_BASE="10"
OPVM_MAC_PREFIX="02:77:00:00:00"
OPVM_FWMARK="0x0f7a"
OPVM_DOCKER_TAG="op-vm-fwd"
OPVM_DNS1="1.1.1.1"
OPVM_DNS2="9.9.9.9"

die() {
  echo "error: $*" >&2
  exit 1
}

log() {
  echo "[op-cloudhv] $*"
}

tap_name_for() {
  printf '%s%d' "$OPVM_TAP_PREFIX" "$1"
}

tap_ip_for() {
  printf '10.77.0.%d' "$((OPVM_IP_BASE + $1))"
}

tap_mac_for() {
  printf '%s:%02x' "$OPVM_MAC_PREFIX" "$((OPVM_IP_BASE + $1))"
}
