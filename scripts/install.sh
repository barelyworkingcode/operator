#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
bindir="${OP_BIN_DIR:-$HOME/bin}"

"$root/scripts/build.sh" >/dev/null

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  arm64|aarch64) arch=arm64 ;;
  x86_64|amd64) arch=amd64 ;;
  *) echo "install: unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac

src="$root/dist/op-$os-$arch"
[ -x "$src" ] || { echo "install: no build for $os/$arch in dist/" >&2; exit 1; }

mkdir -p "$bindir"
ln -sf "$src" "$bindir/op"
echo "op -> $src (in $bindir)"
