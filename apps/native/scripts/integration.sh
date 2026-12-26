#!/usr/bin/env bash
# OperatorCore against a real page: a throwaway dev node (devnode.sh), then the IntegrationTests target.
# Needs Go and git, and a Swift toolchain on PATH (README.md has a rootless one for a Linux worker).
# Any extra arguments go to `swift test`.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
export OP_DEVNODE_DIR=${OP_DEVNODE_DIR:-$(mktemp -d /tmp/op-native-int.XXXXXX)}
trap '"$here/devnode.sh" down' EXIT
"$here/devnode.sh" up >/dev/null
OP_PAGE_LINK=$("$here/devnode.sh" link) OP_INT_DIR="$OP_DEVNODE_DIR/work" OP_INT_CHAT=chat1 OP_INT_TERM=term1 OP_INT_TUI=tui1 OP_INT_MEDIA=media1 \
  swift test --package-path "$here/.." --filter IntegrationTests "$@"
