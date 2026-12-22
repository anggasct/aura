#!/usr/bin/env bash
set -euo pipefail

SHARD="${1:-}"
GO_BIN="${GO:-go}"
APP_PKG="github.com/anggasct/aura/internal/app"

run_app_shard() {
  local idx="$1"
  local total="$2"
  local rem=$((idx - 1))
  local tests=()
  local name
  while IFS= read -r name; do
    [ -n "$name" ] && tests+=("$name")
  done < <(
    "$GO_BIN" test -list '^(Test|Example|Fuzz)' ./internal/app \
      | grep -E '^(Test|Example|Fuzz)' \
      | LC_ALL=C sort \
      | awk -v n="$total" -v r="$rem" '((NR - 1) % n) == r { print }'
  )
  if [ "${#tests[@]}" -eq 0 ]; then
    echo "no tests selected for app shard ${idx}/${total}" >&2
    exit 1
  fi
  local IFS='|'
  local pattern="^(${tests[*]})$"
  unset IFS
  echo "Running app shard ${idx}/${total}: ${#tests[@]} top-level tests in ./internal/app"
  "$GO_BIN" test -race -timeout 15m -run "$pattern" ./internal/app
}

run_packages_shard() {
  local idx="$1"
  local total="$2"
  local rem=$((idx - 1))
  local pkgs=()
  local pkg
  while IFS= read -r pkg; do
    [ -n "$pkg" ] && pkgs+=("$pkg")
  done < <(
    "$GO_BIN" list ./... \
      | grep -v "^${APP_PKG}\$" \
      | LC_ALL=C sort \
      | awk -v n="$total" -v r="$rem" '((NR - 1) % n) == r { print }'
  )
  if [ "${#pkgs[@]}" -eq 0 ]; then
    echo "no packages selected for packages shard ${idx}/${total}" >&2
    exit 1
  fi
  echo "Running packages shard ${idx}/${total}: ${#pkgs[@]} packages"
  "$GO_BIN" test -race -timeout 15m "${pkgs[@]}"
  if [ "$idx" -eq "$total" ]; then
    "$GO_BIN" test -race -tags e2e -count=1 ./internal/channels/terminal/...
  fi
}

case "$SHARD" in
  packages)
    run_packages_shard 1 1
    ;;
  packages-*of*)
    idx="${SHARD#packages-}"
    idx="${idx%%of*}"
    total="${SHARD##*of}"
    run_packages_shard "$idx" "$total"
    ;;
  app-*of*)
    idx="${SHARD#app-}"
    idx="${idx%%of*}"
    total="${SHARD##*of}"
    run_app_shard "$idx" "$total"
    ;;
  app-1|app-2|app-3)
    run_app_shard "${SHARD#app-}" 3
    ;;
  macos-os)
    echo "Running macOS OS-sensitive packages with -race"
    "$GO_BIN" test -race -timeout 15m \
      ./internal/platform/storage/... \
      ./internal/platform/sandbox/... \
      ./internal/platform/capability/... \
      ./internal/platform/secret/... \
      ./internal/platform/appdevice/... \
      ./internal/platform/logging/... \
      ./internal/modules/shellexec/... \
      ./internal/modules/codeexec/... \
      ./internal/modules/filesystem/... \
      ./internal/modules/lsptools/... \
      ./internal/channels/app/... \
      ./internal/channels/terminal/... \
      ./internal/cli/...
    ;;
  *)
    echo "usage: $0 <app-<k>of<n>|packages-<k>of<n>|packages|macos-os>" >&2
    exit 2
    ;;
esac
