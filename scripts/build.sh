#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

version=$(git describe --tags --match 'pre-testing-v2' --always --dirty)
commit=$(git rev-parse --short HEAD)
built=$(date -u +%Y-%m-%dT%H:%M:%SZ)
pkg=barelyworkingcode/operator/internal/buildinfo
ldflags="-s -w -X ${pkg}.Version=${version} -X ${pkg}.Commit=${commit} -X ${pkg}.Built=${built} -X ${pkg}.Stamp=opstamp[${version}]"

mkdir -p dist
find dist -mindepth 1 -delete

for target in darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  goos=${target%/*}
  goarch=${target#*/}
  out="dist/op-${goos}-${goarch}"
  [ "$goos" = windows ] && out="${out}.exe"
  echo "building ${out}"
  CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -tags ts_omit_peerapiserver -trimpath -ldflags "$ldflags" -o "$out" ./cmd/op
done
