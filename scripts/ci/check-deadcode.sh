#!/usr/bin/env bash
set -euo pipefail

# deadcode exits successfully even when it finds unreachable functions.
check() {
  local findings
  findings=$(deadcode "$@" ./...)
  if [[ -n "$findings" ]]; then
    printf '%s\n' "$findings" >&2
    return 1
  fi
}

check
check -test
