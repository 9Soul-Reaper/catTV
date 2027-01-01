#!/usr/bin/env bash
# Build the Windows single-file executable. Works in Git Bash / WSL / Linux (cross-compile).
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/catTV-1.0.1-windows-x64.exe}"
mkdir -p "$(dirname "$OUT")"
(cd "$ROOT/desktop/webui" && go run pack_embed.go)
cd "$ROOT/desktop"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -H=windowsgui -buildid=" -o "$OUT" .
ls -lh "$OUT"
