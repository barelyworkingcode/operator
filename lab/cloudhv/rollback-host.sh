#!/usr/bin/env bash
# Exact, fail-closed rollback for operator lab/cloudhv/setup-host.sh.
#
# Usage: sudo ./rollback-host.sh
#
# Safety invariants:
# - Refuses to run without /etc/op-vm/managed.marker.
# - Removes DOCKER-USER tagged rules BEFORE deleting table inet op_vm.
# - Never modifies net.ipv4.ip_forward or kernel.apparmor_restrict_unprivileged_userns.
# - Never restarts NetworkManager, docker, or libvirtd.
# - Never removes distro-owned AppArmor profiles.
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "$(readlink -f "$0")")" && pwd)
# shellcheck source=common.sh
source "${SCRIPT_DIR}/common.sh"

[ "$(id -u)" -eq 0 ] || die "must run as root (use: sudo $0)"
[ -f "$OPVM_MARKER" ] || die "marker ${OPVM_MARKER} not found; refusing to remove unmanaged host objects"

# Refuse rollback while a Cloud Hypervisor VM is actively running
# (note: Linux comm truncates at 15 chars, so match argv[0] via ps instead of pgrep -x)
if ps -eo pid=,args= | awk '$2 ~ /(^|\/)cloud-hypervisor(-static)?$/ {found=1} END{exit !found}'; then
  die "cloud-hypervisor process is still running; stop all VMs before rollback"
fi

# shellcheck disable=SC1090
source "$OPVM_MARKER"

# 1. Stop & disable WAN refresh timer and op-vm-net.service (invokes op-vm-net-teardown)
if systemctl is-enabled --quiet op-vm-wan-refresh.timer 2>/dev/null; then
  systemctl disable op-vm-wan-refresh.timer >/dev/null
fi
if systemctl is-active --quiet op-vm-wan-refresh.timer 2>/dev/null; then
  systemctl stop op-vm-wan-refresh.timer
fi
systemctl stop op-vm-wan-refresh.service 2>/dev/null || true

if systemctl is-enabled --quiet op-vm-net.service 2>/dev/null; then
  systemctl disable op-vm-net.service >/dev/null
fi
if systemctl is-active --quiet op-vm-net.service 2>/dev/null; then
  systemctl stop op-vm-net.service
fi
# Always run teardown explicitly to ensure clean removal even if unit was inactive
if [ -x "$OPVM_NET_TEARDOWN" ]; then
  "$OPVM_NET_TEARDOWN"
fi

# 2. Remove systemd units and net helper scripts
rm -f "$OPVM_SYSTEMD_UNIT" "$OPVM_WAN_SERVICE" "$OPVM_WAN_TIMER" "$OPVM_NET_SETUP" "$OPVM_NET_TEARDOWN" "$OPVM_WAN_REFRESH"
systemctl daemon-reload
systemctl reset-failed op-vm-net.service op-vm-wan-refresh.service op-vm-wan-refresh.timer 2>/dev/null || true

# 3. Remove standalone nftables file (and dir only if we created it and it is empty)
rm -f "$OPVM_NFT_FILE"
if [ "${NFT_DIR_CREATED:-0}" = "1" ] && [ -d "$OPVM_NFT_DIR" ]; then
  rmdir "$OPVM_NFT_DIR" 2>/dev/null || true
fi

# 4. Remove NetworkManager unmanaged drop-in and reload conf only (no restart)
if [ -f "$OPVM_NM_CONF" ]; then
  rm -f "$OPVM_NM_CONF"
  if command -v nmcli >/dev/null 2>&1 && systemctl is-active --quiet NetworkManager 2>/dev/null; then
    nmcli general reload conf
    log "reloaded NetworkManager configuration (conf only, no restart)"
  fi
fi

# 5. Remove managed AppArmor profile ONLY if we installed one
if [[ "${APPARMOR_MODE:-}" == managed:* ]]; then
  aa_path="${APPARMOR_MODE#managed:}"
  if [ -f "$aa_path" ]; then
    apparmor_parser -R "$aa_path" 2>/dev/null || true
    rm -f "$aa_path"
    log "removed managed AppArmor profile ${aa_path}"
  fi
fi

# 6. Remove installed Cloud Hypervisor binaries and pinned kernel
rm -f "$CHV_BIN_PATH" "$CH_REMOTE_PATH" "$VMLINUX_LINK_PATH" "$VMLINUX_VERSIONED_PATH" "$CHV_MANIFEST_PATH"
rmdir "$CHV_SHARE_DIR" 2>/dev/null || true

# 7. Remove /etc/op-vm state directory
rm -f "$OPVM_POOL_CONF" "$OPVM_MARKER"
rmdir "$OPVM_ETC_DIR" 2>/dev/null || true

log "rollback complete (sysctls and foreign services untouched)"
