#!/usr/bin/env bash
set -euo pipefail

# One-time golden image setup helper for Apple Silicon macOS Tart hosts.
# Clones a Cirrus Labs macOS OCI base image, installs /usr/local/bin/op,
# Tailscale, and xcodegen, configures /etc/synthetic.conf for /mirror and /work,
# and stops the golden VM cleanly.
#
# Usage:
#   OP_BIN=/path/to/op-darwin-arm64 ./drivers/tart-setup.sh [oci-base-image] [golden-name]

BASE_OCI="${1:-${OP_TART_BASE_OCI:-ghcr.io/cirruslabs/macos-golden-gate-xcode:latest}}"
GOLDEN_NAME="${2:-${OP_TART_BASE_IMAGE:-op-macos-base}}"
CPUS="${OP_TART_CPUS:-4}"
MEMORY_MB="${OP_TART_MEMORY_MB:-12288}"
OP_BIN="${OP_BIN:-}"

die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

command -v tart >/dev/null 2>&1 || die "tart is not installed; run: brew install cirruslabs/cli/tart"
command -v jq >/dev/null 2>&1 || die "jq is not installed; run: brew install jq"

if [ -z "$OP_BIN" ]; then
  if [ "$(uname -s)" = "Darwin" ] && [ "$(uname -m)" = "arm64" ] && command -v op >/dev/null 2>&1; then
    OP_BIN="$(command -v op)"
  else
    die "set OP_BIN=/path/to/op-darwin-arm64 before running this script"
  fi
fi
[ -f "$OP_BIN" ] || die "OP_BIN not found: $OP_BIN"

if tart list --format json | jq -e --arg n "$GOLDEN_NAME" '.[] | select(.Name == $n)' >/dev/null 2>&1; then
  die "Tart VM '$GOLDEN_NAME' already exists; delete it first with: tart delete $GOLDEN_NAME"
fi

printf 'Cloning %s -> %s...\n' "$BASE_OCI" "$GOLDEN_NAME"
tart clone "$BASE_OCI" "$GOLDEN_NAME"
tart set "$GOLDEN_NAME" --cpu "$CPUS" --memory "$MEMORY_MB"

LOG_FILE="${TMPDIR:-/tmp}/tart-setup-${GOLDEN_NAME}.log"
printf 'Booting %s headless (log: %s)...\n' "$GOLDEN_NAME" "$LOG_FILE"
nohup tart run "$GOLDEN_NAME" --no-graphics </dev/null >>"$LOG_FILE" 2>&1 &

cleanup() {
  tart stop "$GOLDEN_NAME" >/dev/null 2>&1 || true
}
trap cleanup EXIT

printf 'Waiting for guest agent...\n'
ready=0
for _ in $(seq 1 120); do
  if tart exec "$GOLDEN_NAME" true >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
[ "$ready" -eq 1 ] || die "timed out waiting for guest agent in $GOLDEN_NAME"

printf 'Installing /usr/local/bin/op from %s...\n' "$OP_BIN"
tart exec -i "$GOLDEN_NAME" /bin/sh -c '
  set -e
  sudo mkdir -p /usr/local/bin
  sudo tee /usr/local/bin/op >/dev/null
  sudo chmod 0755 /usr/local/bin/op
  /usr/local/bin/op version
' <"$OP_BIN"

printf 'Configuring /etc/synthetic.conf for /mirror and /work...\n'
tart exec "$GOLDEN_NAME" /bin/sh -c '
  set -e
  guest_user="$(id -un)"
  mkdir -p "$HOME/op-work"
  tmp_conf="$(mktemp)"
  if [ -f /etc/synthetic.conf ]; then
    grep -Ev "^(mirror|work)([[:space:]]|$)" /etc/synthetic.conf >"$tmp_conf" || true
  fi
  # macOS synthetic.conf(5) requires a literal tab between the root name and target path.
  printf "mirror\t/Volumes/My Shared Files/mirror\nwork\tUsers/%s/op-work\n" "$guest_user" >>"$tmp_conf"
  sudo cp "$tmp_conf" /etc/synthetic.conf
  sudo chmod 0644 /etc/synthetic.conf
  rm -f "$tmp_conf"
'

printf 'Installing tailscale and xcodegen via Homebrew...\n'
tart exec "$GOLDEN_NAME" /bin/sh -c '
  set -e
  if command -v brew >/dev/null 2>&1; then
    brew list tailscale >/dev/null 2>&1 || brew install tailscale
    brew list xcodegen >/dev/null 2>&1 || brew install xcodegen
  else
    printf "warning: brew not found in guest; install tailscale and xcodegen manually\n" >&2
  fi
'

printf 'Stopping %s cleanly...\n' "$GOLDEN_NAME"
tart stop "$GOLDEN_NAME"
trap - EXIT

cat <<EOF

Golden image '$GOLDEN_NAME' is ready.

Next steps:
  1. Copy drivers/tart to your chief node at ~/.op/drivers/tart (chmod 0755).
  2. On the chief, configure this host:
       op node set <mac-host> --isolation vm --offers vm=driver:tart
       op node set max-workers 1 --host <mac-host>
  3. Start a worker:
       op start <mac-host> claude --project <name> "build and test"
EOF
