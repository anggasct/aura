#!/usr/bin/env bash
set -euo pipefail

SHARD="${1:-}"
GO_BIN="${GO:-go}"
APP_PKG="github.com/anggasct/aura/internal/app"
APP_SHARDS=3

case "$SHARD" in
  packages)
    pkgs=()
    while IFS= read -r pkg; do
      [ -n "$pkg" ] && pkgs+=("$pkg")
    done < <("$GO_BIN" list ./... | grep -v "^${APP_PKG}\$")
    if [ "${#pkgs[@]}" -eq 0 ]; then
      echo "no packages found outside ${APP_PKG}" >&2
      exit 1
    fi
    echo "Running shard packages: ${#pkgs[@]} packages + terminal e2e"
    "$GO_BIN" test -race -timeout 15m "${pkgs[@]}"
    "$GO_BIN" test -race -tags e2e -count=1 ./internal/channels/terminal/...
    ;;
  app-1|app-2|app-3)
    idx="${SHARD#app-}"
    rem=$((idx - 1))
    tests=()
    while IFS= read -r name; do
      [ -n "$name" ] && tests+=("$name")
    done < <(
      "$GO_BIN" test -list '^(Test|Example|Fuzz)' ./internal/app \
        | grep -E '^(Test|Example|Fuzz)' \
        | LC_ALL=C sort \
        | awk -v n="$APP_SHARDS" -v r="$rem" '((NR - 1) % n) == r { print }'
    )
    if [ "${#tests[@]}" -eq 0 ]; then
      echo "no tests selected for shard ${SHARD}" >&2
      exit 1
    fi
    IFS='|'
    pattern="^(${tests[*]})$"
    unset IFS
    echo "Running shard ${SHARD}: ${#tests[@]} top-level tests in ./internal/app"
    "$GO_BIN" test -race -timeout 15m -run "$pattern" ./internal/app
    ;;
  *)
    echo "usage: $0 <app-1|app-2|app-3|packages>" >&2
    exit 2
    ;;
esac
