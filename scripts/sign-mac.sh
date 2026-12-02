#!/usr/bin/env bash
# Sign the Mac op build with a Developer ID Application identity from the login
# keychain, so macOS can attach Automation permissions to a stable identity.
# Usage: scripts/sign-mac.sh [path]   (default dist/op-darwin-arm64)
# OP_SIGN_IDENTITY pins an identity (name or hash). No notarization.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
bin=${1:-$root/dist/op-darwin-arm64}
ents=$root/scripts/op-mac.entitlements

fail() { echo "sign-mac: $*" >&2; exit 1; }

[ "$(uname -s)" = Darwin ] || fail "runs only on macOS"
case $bin in -*) fail "path starts with a dash: $bin" ;; esac
[ -f "$bin" ] || fail "binary not found: $bin"
[ -f "$ents" ] || fail "entitlements not found: $ents"

identity=${OP_SIGN_IDENTITY:-}
if [ -z "$identity" ]; then
  identity=$(security find-identity -v -p codesigning |
    grep "Developer ID Application" | grep -o '"[^"]*"' | head -1 | tr -d '"' || true)
fi
[ "$identity" != - ] || fail "ad-hoc identity refused"
[ -n "$identity" ] || fail "no Developer ID Application identity in the keychain (set OP_SIGN_IDENTITY to pin one)"

echo "sign-mac: signing $bin"
codesign --force --sign "$identity" --options runtime --timestamp \
  --entitlements "$ents" "$bin" || fail "codesign failed for $bin"
codesign --verify --strict --verbose=2 "$bin" || fail "signature verification failed for $bin"
codesign -dvvvv "$bin" 2>&1 | grep -E '^(Authority|TeamIdentifier)=' || fail "no Authority line in signature of $bin"
