#!/usr/bin/env bash
# Build the embedded tsnet C archive (libop_tsnet.a + libop_tsnet.h) for Linux
# or package an Apple XCFramework (macos-arm64, ios-arm64, ios-arm64-simulator).
#
# Usage:
#   apps/native/scripts/build-tsnet.sh --linux
#   apps/native/scripts/build-tsnet.sh --apple
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
NATIVE_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_ROOT="$(cd "$NATIVE_DIR/../.." && pwd)"
BRIDGE_PKG="./apps/native/tsnet-bridge"
BUILD_ROOT="$NATIVE_DIR/tsnet-bridge/build"
XCFRAMEWORK_OUT="$NATIVE_DIR/App/Frameworks/OperatorTSNet.xcframework"
GO_TAGS="ts_omit_peerapiserver"

usage() {
  echo "Usage: $0 [--linux | --apple]" >&2
  exit 2
}

write_modulemap() {
  local header_dir="$1"
  cat >"$header_dir/module.modulemap" <<'EOF'
module OperatorTSNet {
    header "libop_tsnet.h"
    export *
}
EOF
}

build_linux() {
  local out_dir="$BUILD_ROOT/linux"
  mkdir -p "$out_dir"

  # Support rootless Linux worker containers that ship clang in ~/toolchains and sysroot in ~/sysroot.
  if [ -z "${CC:-}" ]; then
    if command -v cc >/dev/null 2>&1; then
      export CC="cc"
    elif [ -x "$HOME/toolchains/swift-6.2.1-RELEASE-debian12/usr/bin/clang" ]; then
      export CC="$HOME/toolchains/swift-6.2.1-RELEASE-debian12/usr/bin/clang"
      if [ -d "$HOME/sysroot" ]; then
        export SDKROOT="${SDKROOT:-$HOME/sysroot}"
      fi
    fi
  fi

  local ldflags=""
  if ! command -v ar >/dev/null 2>&1; then
    if [ -x "$HOME/toolchains/swift-6.2.1-RELEASE-debian12/usr/bin/llvm-ar" ]; then
      ldflags="-extar=$HOME/toolchains/swift-6.2.1-RELEASE-debian12/usr/bin/llvm-ar"
    elif command -v llvm-ar >/dev/null 2>&1; then
      ldflags="-extar=$(command -v llvm-ar)"
    fi
  fi

  echo "Building Linux c-archive into $out_dir..."
  (
    cd "$REPO_ROOT"
    CGO_ENABLED=1 go build \
      -buildmode=c-archive \
      -tags "$GO_TAGS" \
      -trimpath \
      ${ldflags:+-ldflags "$ldflags"} \
      -o "$out_dir/libop_tsnet.a" \
      "$BRIDGE_PKG"
  )
  write_modulemap "$out_dir"
  echo "Built: $out_dir/libop_tsnet.a and $out_dir/libop_tsnet.h"
}

build_apple_slice() {
  local name="$1"
  local goos="$2"
  local goarch="$3"
  local sdk="$4"
  local extra_cflags="${5:-}"
  local slice_dir="$BUILD_ROOT/apple/$name"
  local headers_dir="$slice_dir/Headers"

  rm -rf "$slice_dir"
  mkdir -p "$headers_dir"

  local sdk_path
  sdk_path="$(xcrun --sdk "$sdk" --show-sdk-path)"
  local clang_bin
  clang_bin="$(xcrun --sdk "$sdk" --find clang)"

  echo "Building Apple slice $name (GOOS=$goos GOARCH=$goarch SDK=$sdk)..."
  (
    cd "$REPO_ROOT"
    CGO_ENABLED=1 \
    GOOS="$goos" \
    GOARCH="$goarch" \
    CC="$clang_bin" \
    CGO_CFLAGS="-isysroot $sdk_path $extra_cflags" \
    CGO_LDFLAGS="-isysroot $sdk_path $extra_cflags" \
    go build \
      -buildmode=c-archive \
      -tags "$GO_TAGS" \
      -trimpath \
      -o "$slice_dir/libop_tsnet.a" \
      "$BRIDGE_PKG"
  )
  mv "$slice_dir/libop_tsnet.h" "$headers_dir/libop_tsnet.h"
  write_modulemap "$headers_dir"
}

build_apple() {
  if [ "$(uname -s)" != "Darwin" ]; then
    echo "error: --apple must be run on macOS with Xcode command line tools" >&2
    exit 1
  fi

  build_apple_slice "macos-arm64" "darwin" "arm64" "macosx" "-mmacosx-version-min=14.0"
  build_apple_slice "ios-arm64" "ios" "arm64" "iphoneos" "-miphoneos-version-min=17.0"
  build_apple_slice "ios-arm64-simulator" "ios" "arm64" "iphonesimulator" "-target arm64-apple-ios17.0-simulator"

  mkdir -p "$(dirname "$XCFRAMEWORK_OUT")"
  rm -rf "$XCFRAMEWORK_OUT"

  echo "Creating XCFramework at $XCFRAMEWORK_OUT..."
  xcodebuild -create-xcframework \
    -library "$BUILD_ROOT/apple/macos-arm64/libop_tsnet.a" \
    -headers "$BUILD_ROOT/apple/macos-arm64/Headers" \
    -library "$BUILD_ROOT/apple/ios-arm64/libop_tsnet.a" \
    -headers "$BUILD_ROOT/apple/ios-arm64/Headers" \
    -library "$BUILD_ROOT/apple/ios-arm64-simulator/libop_tsnet.a" \
    -headers "$BUILD_ROOT/apple/ios-arm64-simulator/Headers" \
    -output "$XCFRAMEWORK_OUT"

  echo "Built: $XCFRAMEWORK_OUT"
}

case "${1:-}" in
  --linux) build_linux ;;
  --apple) build_apple ;;
  *) usage ;;
esac
