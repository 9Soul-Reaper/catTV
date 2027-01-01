#!/usr/bin/env bash
# One-shot publish helper for environments where the desktop connector cannot
# create repositories. Requires git, curl and a GitHub token with `repo` (+ workflow).
#
#   GITHUB_TOKEN=ghp_xxx bash scripts/publish-github.sh [owner/repo]
#
# The script creates the repository (if missing), pushes `main` and the v1.0.0
# tag, then creates/updates the GitHub Release with the locally built installers.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
REPO="${1:-9Soul-Reaper/catTV}"
OWNER="${REPO%%/*}"; NAME="${REPO##*/}"
VERSION="1.0.3"
: "${GITHUB_TOKEN:?请先设置 GITHUB_TOKEN（需要 repo 与 workflow 权限）}"
API="https://api.github.com"
AUTH=(-H "Authorization: Bearer ${GITHUB_TOKEN}" -H "Accept: application/vnd.github+json")

echo "==> 1/4 ensure repository ${REPO}"
if ! curl -fsS "${AUTH[@]}" "$API/repos/${REPO}" >/dev/null 2>&1; then
  curl -fsS -X POST "${AUTH[@]}" "$API/user/repos" \
    -d "{\"name\":\"${NAME}\",\"description\":\"catTV · 喵一下，开播 — 轻量、快速、干净的跨平台影视聚合播放器\",\"private\":false}" >/dev/null
fi

echo "==> 2/4 push source (main + v${VERSION})"
git -C "$ROOT" remote remove origin 2>/dev/null || true
git -C "$ROOT" remote add origin "https://x-access-token:${GITHUB_TOKEN}@github.com/${REPO}.git"
git -C "$ROOT" push -u origin HEAD:main
git -C "$ROOT" push -f origin "v${VERSION}"

echo "==> 3/4 create or update release v${VERSION}"
NOTES="$(cat "$ROOT/docs/RELEASE_NOTES.md")"
BODY="$(python3 - "$NOTES" "$VERSION" <<'PY'
import json, sys
v = sys.argv[2]
print(json.dumps({"tag_name": "v" + v, "name": "catTV v" + v + " · 喵一下，开播", "body": sys.argv[1], "draft": False, "prerelease": False}, ensure_ascii=False))
PY
)"
REL_ID="$(curl -fsS "${AUTH[@]}" "$API/repos/${REPO}/releases/tags/v${VERSION}" 2>/dev/null | python3 -c "import sys,json;print(json.load(sys.stdin).get('id',''))" 2>/dev/null || true)"
if [ -z "$REL_ID" ]; then
  REL_ID="$(printf '%s' "$BODY" | curl -fsS -X POST "${AUTH[@]}" "$API/repos/${REPO}/releases" -d @- | python3 -c "import sys,json;print(json.load(sys.stdin)['id'])")"
else
  printf '%s' "$BODY" | curl -fsS -X PATCH "${AUTH[@]}" "$API/repos/${REPO}/releases/${REL_ID}" -d @- >/dev/null
fi

echo "==> 4/4 upload assets from dist/"
for f in \
  "$ROOT/dist/catTV-${VERSION}-windows-x64.exe" \
  "$ROOT/dist/catTV-${VERSION}-android.apk" \
  "$ROOT/dist/catTV-${VERSION}-linux-x64.tar.gz" \
  "$ROOT/dist/catTV-${VERSION}-linux-amd64.deb" \
  "$ROOT/dist/SHA256SUMS.txt"; do
  [ -f "$f" ] || { echo "skip missing $f"; continue; }
  name="$(basename "$f")"
  curl -fsS -X DELETE "${AUTH[@]}" "$API/repos/${REPO}/releases/assets/$(curl -fsS "${AUTH[@]}" "$API/repos/${REPO}/releases/${REL_ID}/assets" | python3 -c "import sys,json;n='${name}';print(next((a['id'] for a in json.load(sys.stdin) if a['name']==n),''))" 2>/dev/null || true)" >/dev/null 2>&1 || true
  curl -fsS -X POST "${AUTH[@]}" -H "Content-Type: application/octet-stream" \
    --data-binary "@$f" "https://uploads.github.com/repos/${REPO}/releases/${REL_ID}/assets?name=${name}" >/dev/null
  echo "    uploaded ${name}"
 done
echo "Done: https://github.com/${REPO}/releases/tag/v${VERSION}"
