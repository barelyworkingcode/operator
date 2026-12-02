#!/usr/bin/env bash
# Rootless rootfs ext4 builder using buildah build -> buildah unshare + mke2fs -d.
# Runs strictly unprivileged (no sudo, no dockerd).
#
# Usage: ./build-rootfs.sh [--containerfile PATH] [--context DIR] [--tag TAG] [--out-dir DIR] [--size SIZE] [--build-arg K=V] [--no-cache]
set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "$(readlink -f "$0")")" && pwd)
# shellcheck source=common.sh
source "${SCRIPT_DIR}/common.sh"

[ "$(id -u)" -ne 0 ] || die "build-rootfs.sh must run unprivileged (not as root)"

CONTAINERFILE="${SCRIPT_DIR}/Containerfile.spike"
CONTEXT_DIR="${SCRIPT_DIR}"
IMAGE_TAG="localhost/op-cloudhv-rootfs:latest"
STATE_DIR="${XDG_STATE_HOME:-$HOME/.local/state}/op-cloudhv"
OUT_DIR="${STATE_DIR}/images"
ROOTFS_SIZE=""
NO_CACHE=0
EXTRA_BUILD_ARGS=()

while [ $# -gt 0 ]; do
  case "$1" in
    --containerfile) CONTAINERFILE="$2"; shift 2 ;;
    --context) CONTEXT_DIR="$2"; shift 2 ;;
    --tag) IMAGE_TAG="$2"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    --size) ROOTFS_SIZE="$2"; shift 2 ;;
    --build-arg) EXTRA_BUILD_ARGS+=(--build-arg "$2"); shift 2 ;;
    --no-cache) NO_CACHE=1; shift ;;
    -h|--help)
      sed -n '2,6p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) die "unknown argument: $1" ;;
  esac
done

[ -f "$CONTAINERFILE" ] || die "Containerfile not found: $CONTAINERFILE"
[ -d "$CONTEXT_DIR" ] || die "context directory not found: $CONTEXT_DIR"

mkdir -p "$STATE_DIR" "$OUT_DIR"
chmod 0700 "$STATE_DIR"

# buildah build defaults to --layers=false: without it a rebuild reuses no layer.
BUILD_ARGS=(--layers --tag "$IMAGE_TAG" -f "$CONTAINERFILE")
[ "$NO_CACHE" -eq 1 ] && BUILD_ARGS+=(--no-cache)
BUILD_ARGS+=("${EXTRA_BUILD_ARGS[@]}")

t0=$(date +%s%3N)
log "building OCI image rootlessly via buildah (${CONTAINERFILE})..."
buildah build "${BUILD_ARGS[@]}" "$CONTEXT_DIR"
t1=$(date +%s%3N)

OUT_IMG="${OUT_DIR}/template.ext4"
OUT_TMP="${OUT_DIR}/.template.ext4.tmp.$$"
trap 'rm -f "$OUT_TMP"' EXIT

log "exporting rootfs to sparse ext4 via buildah unshare + mke2fs -d..."
# Run mount + mke2fs -d inside buildah's unprivileged user namespace so subuid file ownership is preserved.
buildah unshare env IMAGE_TAG="$IMAGE_TAG" OUT_TMP="$OUT_TMP" ROOTFS_SIZE="$ROOTFS_SIZE" bash -euo pipefail -c '
  cid=$(buildah from "$IMAGE_TAG")
  trap "buildah umount \"\$cid\" >/dev/null 2>&1 || true; buildah rm \"\$cid\" >/dev/null 2>&1 || true" EXIT
  mnt=$(buildah mount "$cid")

  if [ -z "$ROOTFS_SIZE" ]; then
    used_mb=$(du -sm "$mnt" | awk "{print \$1}")
    # Add 50% + 128 MiB headroom for ext4 metadata/inodes
    size_mb=$(( used_mb + used_mb / 2 + 128 ))
    ROOTFS_SIZE="${size_mb}M"
  fi

  rm -f "$OUT_TMP"
  truncate -s "$ROOTFS_SIZE" "$OUT_TMP"
  /usr/sbin/mke2fs -q -t ext4 -O ^has_journal -L op-rootfs -d "$mnt" "$OUT_TMP"
'
t2=$(date +%s%3N)

mv -f "$OUT_TMP" "$OUT_IMG"
chmod 0644 "$OUT_IMG"
trap - EXIT

actual_size=$(du -h "$OUT_IMG" | awk '{print $1}')
virtual_size=$(stat -c %s "$OUT_IMG" | awk '{printf "%.1fM", $1/1048576}')
log "built ${OUT_IMG}: actual=${actual_size} virtual=${virtual_size} buildah_ms=$((t1-t0)) ext4_ms=$((t2-t1)) total_ms=$((t2-t0))"
