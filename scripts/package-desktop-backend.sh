#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 2 ]; then
  printf 'usage: %s <goos> <goarch>\n' "$0" >&2
  exit 1
fi

GOOS_TARGET="$1"
GOARCH_TARGET="$2"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
OUTPUT_ROOT="$ROOT_DIR/desktop/out/input/${GOOS_TARGET}-${GOARCH_TARGET}"
BACKEND_ROOT="$OUTPUT_ROOT/backend"
TEMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TEMP_ROOT"' EXIT

assert_windows_launcher_binary() {
  local file="$1"
  local goarch="$2"
  local expected_machine mz offset_hex offset header machine
  case "$goarch" in
    amd64) expected_machine="8664" ;;
    arm64) expected_machine="aa64" ;;
    *)
      printf 'unsupported Windows launcher architecture: %s\n' "$goarch" >&2
      exit 1
      ;;
  esac
  mz="$(od -An -tx1 -N2 "$file" | tr -d ' \n')"
  if [ "$mz" != "4d5a" ]; then
    printf 'Windows launcher is not a PE executable: %s\n' "$file" >&2
    exit 1
  fi
  offset_hex="$(od -An -tx1 -j 60 -N 4 "$file" | tr -d ' \n')"
  if [ "${#offset_hex}" -ne 8 ]; then
    printf 'Windows launcher has a truncated PE header: %s\n' "$file" >&2
    exit 1
  fi
  offset=$((16#${offset_hex:6:2}${offset_hex:4:2}${offset_hex:2:2}${offset_hex:0:2}))
  header="$(od -An -tx1 -j "$offset" -N 6 "$file" | tr -d ' \n')"
  if [ "${#header}" -ne 12 ] || [ "${header:0:8}" != "50450000" ]; then
    printf 'Windows launcher has an invalid PE header: %s\n' "$file" >&2
    exit 1
  fi
  machine="${header:10:2}${header:8:2}"
  if [ "$machine" != "$expected_machine" ]; then
    printf 'Windows launcher PE machine 0x%s does not match target %s (expected 0x%s): %s\n' \
      "$machine" "$goarch" "$expected_machine" "$file" >&2
    exit 1
  fi
  if ! LC_ALL=C grep -a -q -E 'csgclaw-windows-launcher/v[0-9][0-9]*' "$file"; then
    printf 'Windows launcher is missing its version marker: %s\n' "$file" >&2
    exit 1
  fi
}

case "$OUTPUT_ROOT" in
  "$ROOT_DIR"/desktop/out/input/*) ;;
  *)
    printf 'refuse to replace unexpected desktop output path: %s\n' "$OUTPUT_ROOT" >&2
    exit 1
    ;;
esac

rm -rf "$OUTPUT_ROOT"
mkdir -p "$BACKEND_ROOT" "$TEMP_ROOT/release"

(
  cd "$ROOT_DIR"
  APP=csgclaw \
    VERSION="${VERSION:-dev}" \
    COMMIT="${COMMIT:-unknown}" \
    BUILD_TIME="${BUILD_TIME:-unknown}" \
    DIST_DIR="$TEMP_ROOT/release" \
    GOWORK=off \
    "$SCRIPT_DIR/package-release.sh" "$GOOS_TARGET" "$GOARCH_TARGET" >/dev/null
)

if [ "$GOOS_TARGET" = "windows" ]; then
  archive="$(find "$TEMP_ROOT/release" -maxdepth 1 -type f -name 'csgclaw_*.zip' -print -quit)"
  if [ -z "$archive" ]; then
    printf 'desktop backend archive was not produced for windows/%s\n' "$GOARCH_TARGET" >&2
    exit 1
  fi
  unzip -q "$archive" -d "$BACKEND_ROOT"
else
  archive="$(find "$TEMP_ROOT/release" -maxdepth 1 -type f -name 'csgclaw_*.tar.gz' -print -quit)"
  if [ -z "$archive" ]; then
    printf 'desktop backend archive was not produced for %s/%s\n' "$GOOS_TARGET" "$GOARCH_TARGET" >&2
    exit 1
  fi
  tar -xzf "$archive" -C "$BACKEND_ROOT"
fi

test -f "$BACKEND_ROOT/csgclaw/.csgclaw-bundle.json"
if [ "$GOOS_TARGET" = "windows" ]; then
  test -f "$BACKEND_ROOT/csgclaw/bin/codex.exe"
  test -f "$BACKEND_ROOT/csgclaw/bin/cua-driver.exe"
  test -f "$BACKEND_ROOT/csgclaw/bin/rclone.exe"
  test -f "$BACKEND_ROOT/csgclaw/bin/winfsp-2.1.25156.msi"
  (
    cd "$ROOT_DIR"
    env \
      CGO_ENABLED=0 \
      GOOS="$GOOS_TARGET" \
      GOARCH="$GOARCH_TARGET" \
      GOWORK=off \
      go build \
        -ldflags "-s -w -H=windowsgui" \
        -o "$OUTPUT_ROOT/csgclaw-update-helper.exe" \
        ./cmd/csgclaw-desktop-update-helper
  )
  test -f "$OUTPUT_ROOT/csgclaw-update-helper.exe"
  (
    cd "$ROOT_DIR"
    env \
      CGO_ENABLED=0 \
      GOOS="$GOOS_TARGET" \
      GOARCH="$GOARCH_TARGET" \
      GOWORK=off \
      go build \
        -ldflags "-s -w -H=windowsgui" \
        -o "$OUTPUT_ROOT/csgclaw-launcher.exe" \
        ./cmd/csgclaw-desktop-launcher
  )
  test -f "$OUTPUT_ROOT/csgclaw-launcher.exe"
  assert_windows_launcher_binary "$OUTPUT_ROOT/csgclaw-launcher.exe" "$GOARCH_TARGET"
else
  test -f "$BACKEND_ROOT/csgclaw/bin/codex"
  test -f "$BACKEND_ROOT/csgclaw/bin/cua-driver"
fi
printf 'Desktop backend ready: %s\n' "$BACKEND_ROOT/csgclaw"
