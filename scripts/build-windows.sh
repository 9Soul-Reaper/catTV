#!/usr/bin/env bash
# Build the Windows single-file executable. Works in Git Bash / WSL / Linux (cross-compile).
# Optional: UPX compression (set UPX_BIN or put `upx` on PATH) shrinks the EXE by ~65%.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/catTV-1.0.7-windows-x64.exe}"
mkdir -p "$(dirname "$OUT")"
(cd "$ROOT/desktop/webui" && go run pack_embed.go)
cd "$ROOT/desktop"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -tags nethttpomithttp2 -ldflags "-s -w -H=windowsgui -buildid=" -o "$OUT" .

UPX_BIN="${UPX_BIN:-}"
if [ -z "$UPX_BIN" ] && command -v upx >/dev/null 2>&1; then UPX_BIN="$(command -v upx)"; fi
if [ -z "$UPX_BIN" ] && [ -x "$ROOT/../.tools/upx/upx-5.3.1-win64/upx.exe" ]; then UPX_BIN="$ROOT/../.tools/upx/upx-5.3.1-win64/upx.exe"; fi
if [ -n "$UPX_BIN" ]; then
  if ! "$UPX_BIN" -q --best --lzma "$OUT"; then
    echo "upx failed: keeping the unpacked binary" >&2
  fi
fi
ls -lh "$OUT"
