#!/bin/sh
# Keep binding tools out of the desktop module graph.
set -eu
target=${1:-}
case "$target" in
  ios|android) ;;
  *) echo "Usage: mobile/bind.sh ios|android" >&2; exit 2 ;;
esac
root=$(CDPATH='' cd -- "$(dirname "$0")/.." && pwd)
cd "$root"
version=v0.0.0-20261210021432-8278c22f72ca
work=$(mktemp -d "${TMPDIR:-/tmp}/kitehop-bind.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/src/mobile" "$work/bin"
cp go.mod go.sum "$work/src/"
cp -R internal proto "$work/src/"
cp -R mobile/core "$work/src/mobile/"
export GOWORK=off GOBIN="$work/bin" PATH="$work/bin:$PATH"
cd "$work/src"
go install "golang.org/x/mobile/cmd/gomobile@$version" "golang.org/x/mobile/cmd/gobind@$version"
go get "golang.org/x/mobile/bind@$version"
case "$target" in
  ios)
    out="$root/mobile/ios/Frameworks"
    mkdir -p "$out"
    gomobile bind -trimpath -target=ios,iossimulator -iosversion=18.0 -o "$out/Core.xcframework" ./mobile/core
    ;;
  android)
    out="$root/mobile/android/libs"
    mkdir -p "$out"
    gomobile bind -trimpath -tags=sqlite_omit_load_extension -target=android/arm64,android/amd64 -androidapi=26 -o "$out/kitehop.aar" ./mobile/core
    ;;
esac
