#!/usr/bin/env bash
set -euo pipefail
target=$1
version=$(python3 -c 'import json;print(json.load(open("mygo.json"))["version"])')
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
out="$PWD/build/packages"
mkdir -p "$out"
app="shoal-$version"
case "$target" in
  engine)
    for arch in amd64 arm64; do
      make engine-macos engine-linux engine-windows MACOS_ARCH="$arch" LINUX_ARCH="$arch" WINDOWS_ARCH="$arch"
      prefix="$out/shoal-engine-$version"
      for os in darwin linux; do
        tar -czf "$prefix-${os/darwin/macos}-$arch.tar.gz" -C "build/engine/$os-$arch" shoald shoalctl
      done
      zip -j "$prefix-windows-$arch.zip" "build/engine/windows-$arch/"{shoald,shoalctl}.exe
    done
    ;;
  linux)
    for arch in amd64 arm64; do
      make linux LINUX_ARCH="$arch"
      cp "build/linux-$arch/$app-linux-$arch.tar.gz" "$out/"
    done
    ;;
  windows)
    for arch in amd64 arm64; do
      make windows WINDOWS_ARCH="$arch"
      cp "build/windows-$arch/shoal-setup-$version-$arch.exe" "$out/$app-windows-$arch-setup.exe"
    done
    ;;
  macos)
    make macos
    cp "build/darwin-universal/$app.dmg" "$out/$app-macos-universal.dmg"
    ;;
  ios)
    make ipa ipa-ios16
    for profile in ios17 ios16; do
      cp "build/ios-arm64/$profile/$app-$profile-unsigned.ipa" "$out/"
    done
    ;;
  android)
    make android
    cp "build/android/$app.apk" "$out/$app-android.apk"
    ;;
  *) echo "Unknown target: $target" >&2; exit 1 ;;
esac
