#!/usr/bin/env bash
# With no argument, build the framework for standalone use under core/build.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
out=${1:-"$here/build"}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$here"

work=$(mktemp -d "$out/.ios-core.XXXXXXXX")
framework="$out/libcore.xcframework"
cleanup() {
  if [[ -d "$work/previous" && ! -e "$framework" ]]; then
    mv "$work/previous" "$framework" || return 1
  fi
  rm -rf "$work"
}
trap cleanup EXIT

build_archive() {
  local sdk=$1 name=$2 target=$3 sysroot compiler flags
  sysroot=$(xcrun --sdk "$sdk" --show-sdk-path)
  compiler=$(xcrun --sdk "$sdk" --find clang)
  flags="-isysroot \"$sysroot\" -target $target"
  CGO_ENABLED=1 GOOS=ios GOARCH=arm64 CC="\"$compiler\"" \
    CGO_CFLAGS="$flags" CGO_LDFLAGS="$flags" \
    go build -trimpath -buildmode=c-archive -ldflags='-s -w' \
      -o "$work/libcore-$name.a" .
  # The headers folder is copied recursively by xcodebuild. Never include .a files.
  mkdir "$work/$name"
  mv "$work/libcore-$name.h" "$work/$name/libcore.h"
}

# Names must match Runner's existing -force_load paths.
build_archive iphoneos device arm64-apple-ios15.0
build_archive iphonesimulator sim arm64-apple-ios15.0-simulator
xcodebuild -create-xcframework \
  -library "$work/libcore-device.a" -headers "$work/device" \
  -library "$work/libcore-sim.a" -headers "$work/sim" \
  -output "$work/libcore.xcframework"

for slice in ios-arm64/libcore-device.a ios-arm64-simulator/libcore-sim.a; do
  [[ -s "$work/libcore.xcframework/$slice" ]] || { echo "Missing $slice" >&2; exit 1; }
done
if [[ -e "$framework" ]]; then
  mv "$framework" "$work/previous"
fi
mv "$work/libcore.xcframework" "$framework"
echo "Installed $framework"
