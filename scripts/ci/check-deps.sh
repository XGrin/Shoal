#!/usr/bin/env bash
set -euo pipefail

check() {
  local target=$1 forbidden=$2 graph
  shift 2
  graph=$(GOOS="$target" go list -deps "$@")
  if grep -E "$forbidden" <<<"$graph"; then
    echo "Unexpected dependency for $target: $*" >&2
    exit 1
  fi
}

ui='^github.com/(egoist/mygo|XGrin/Shoal/internal/ui)(/|$)'
core='^github.com/XGrin/Shoal/internal/(daemon|engine|harness|localengine)(/|$)'
for os in linux darwin windows; do
  check "$os" "$ui" ./cmd/shoald ./cmd/shoalctl
  check "$os" "$ui" ./internal/client
done
for os in ios android; do
  GOARCH=arm64 CGO_ENABLED=1 check "$os" "$core|^github.com/(aymanbagabas/go-pty|creack/pty)" ./cmd/shoal
done
