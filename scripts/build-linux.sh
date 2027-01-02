#!/usr/bin/env bash
# Build Linux deliverables from the shared Go source and web UI:
#   dist/catTV-<ver>-linux-x64.tar.gz   portable bundle (binary + .desktop + icon + install.sh)
#   dist/catTV-<ver>-amd64.deb          Debian/Ubuntu package (usr/bin + desktop entry + icon)
#
# The Linux build runs the same embedded local server as the desktop app and
# opens the UI in the default browser, so it needs no GTK/WebKit runtime.
# Requirements: Go 1.23+, python3, tar (no dpkg-deb needed).
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION="${VERSION:-1.0.9}"
ARCH="${ARCH:-amd64}"
BIN="$ROOT/dist/catTV-${VERSION}-linux-x64"
TAROUT="$ROOT/dist/catTV-${VERSION}-linux-x64.tar.gz"
DEBOUT="$ROOT/dist/catTV-${VERSION}-linux-${ARCH}.deb"
WORK="$ROOT/build/linux"
PKGNAME="catTV-${VERSION}-linux-x64"

mkdir -p "$ROOT/dist" "$WORK"

echo "==> 1/4 build Linux binary (GOOS=linux GOARCH=amd64, static)"
(cd "$ROOT/desktop/webui" && go run pack_embed.go)
(cd "$ROOT/desktop" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -tags nethttpomithttp2 -ldflags "-s -w -buildid=" -o "$BIN" .)
chmod +x "$BIN"

# Optional UPX pass: ~65% smaller core binary (still a normal static ELF).
UPX_BIN="${UPX_BIN:-}"
if [ -z "$UPX_BIN" ] && command -v upx >/dev/null 2>&1; then UPX_BIN="$(command -v upx)"; fi
if [ -z "$UPX_BIN" ] && [ -x "$ROOT/../.tools/upx/upx-5.3.1-win64/upx.exe" ]; then UPX_BIN="$ROOT/../.tools/upx/upx-5.3.1-win64/upx.exe"; fi
if [ -n "$UPX_BIN" ]; then
  if ! "$UPX_BIN" -q --best --lzma "$BIN"; then
    echo "upx failed: keeping the unpacked binary" >&2
  fi
fi
chmod +x "$BIN"

ICON="$ROOT/branding/icon-256.png"
if [ ! -f "$ICON" ]; then
  ICON="$ROOT/android/app/src/main/res/mipmap-xxxhdpi/ic_launcher.png"
fi

echo "==> 2/4 stage portable bundle"
rm -rf "$WORK/bundle"
mkdir -p "$WORK/bundle/$PKGNAME"
cp "$BIN" "$WORK/bundle/$PKGNAME/catTV"
chmod +x "$WORK/bundle/$PKGNAME/catTV"
cp "$ICON" "$WORK/bundle/$PKGNAME/catTV.png"
cat > "$WORK/bundle/$PKGNAME/cattv.desktop" <<DESK
[Desktop Entry]
Type=Application
Name=catTV
Name[zh_CN]=catTV
Comment=喵一下，开播 — 轻量影视聚合播放器
Exec=catTV
Icon=catTV
Terminal=false
Categories=AudioVideo;Video;Player;
StartupNotify=true
StartupWMClass=catTV
DESK
cat > "$WORK/bundle/$PKGNAME/install.sh" <<'INSTALL'
#!/usr/bin/env bash
# Per-user install (no root needed): copies the app into ~/.local and adds a menu entry.
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PREFIX="${PREFIX:-$HOME/.local}"
mkdir -p "$PREFIX/bin" "$PREFIX/share/applications" "$PREFIX/share/icons/hicolor/256x256/apps"
install -m 0755 "$HERE/catTV" "$PREFIX/bin/catTV"
install -m 0644 "$HERE/catTV.png" "$PREFIX/share/icons/hicolor/256x256/apps/catTV.png"
sed "s|^Exec=.*|Exec=$PREFIX/bin/catTV|; s|^Icon=.*|Icon=$PREFIX/share/icons/hicolor/256x256/apps/catTV.png|" \
  "$HERE/cattv.desktop" > "$PREFIX/share/applications/cattv.desktop"
update-desktop-database "$PREFIX/share/applications" >/dev/null 2>&1 || true
gtk-update-icon-cache -q "$PREFIX/share/icons/hicolor" >/dev/null 2>&1 || true
echo "catTV 已安装到 $PREFIX/bin/catTV"
echo "在应用菜单里搜索 catTV 即可启动，或在终端执行：catTV"
INSTALL
chmod +x "$WORK/bundle/$PKGNAME/install.sh"
cat > "$WORK/bundle/$PKGNAME/README.txt" <<'TXT'
catTV · Linux x64 便携包
========================

运行：
  ./catTV               启动本地服务并用默认浏览器打开界面（模式类似本地 Web 应用）
  ./catTV --no-open     只启动服务并打印带令牌的界面地址
  ./catTV --serve       JSON 风格的本地服务模式（自动化/调试）
  ./catTV --version     打印版本号
  ./catTV --data-dir D  指定数据目录（默认 ~/.config/catTV）

安装到应用菜单（当前用户，无需 root）：
  bash install.sh

说明：
  · 数据目录为 ~/.config/catTV，卸载时删除即可。
  · 依赖：桌面环境 + xdg-open（任意现代浏览器即可），无需 GTK/WebKit 运行库。
  · 需要图形桌面；纯命令行服务器可用 --serve 配合浏览器远程访问（请自行做好端口与令牌保护）。
TXT
python3 - "$WORK/bundle" "$PKGNAME" "$TAROUT" <<'PYTAR'
import os, sys, tarfile
base, top, out = sys.argv[1], sys.argv[2], sys.argv[3]
with tarfile.open(out, "w:gz", format=tarfile.GNU_FORMAT) as tf:
    for dp, dn, fn in os.walk(os.path.join(base, top)):
        dn.sort(); fn.sort()
        for name in fn:
            full = os.path.join(dp, name)
            rel = os.path.relpath(full, base).replace(os.sep, "/")
            st = os.stat(full)
            ti = tarfile.TarInfo(rel)
            ti.size = st.st_size; ti.mtime = int(st.st_mtime); ti.uid = 0; ti.gid = 0
            ti.uname = "root"; ti.gname = "root"
            ti.mode = 0o755 if name in ("catTV", "install.sh") else 0o644
            with open(full, "rb") as fh:
                tf.addfile(ti, fh)
PYTAR

echo "==> 3/4 stage .deb payload"
DEBROOT="$WORK/debroot"
rm -rf "$DEBROOT"
mkdir -p "$DEBROOT/DEBIAN" "$DEBROOT/usr/bin" "$DEBROOT/usr/share/applications" \
  "$DEBROOT/usr/share/icons/hicolor/256x256/apps" "$DEBROOT/usr/share/doc/cattv"
cp "$BIN" "$DEBROOT/usr/bin/catTV"
chmod 0755 "$DEBROOT/usr/bin/catTV"
cp "$ICON" "$DEBROOT/usr/share/icons/hicolor/256x256/apps/catTV.png"
cp "$WORK/bundle/$PKGNAME/cattv.desktop" "$DEBROOT/usr/share/applications/cattv.desktop"
sed -i 's|^Exec=catTV|Exec=/usr/bin/catTV|; s|^Icon=catTV|Icon=/usr/share/icons/hicolor/256x256/apps/catTV.png|' "$DEBROOT/usr/share/applications/cattv.desktop"
cp "$ROOT/README.md" "$DEBROOT/usr/share/doc/cattv/README.md" 2>/dev/null || true
INSTALLED_KB="$(du -sk "$DEBROOT/usr" | awk '{print $1}')"
cat > "$DEBROOT/DEBIAN/control" <<CONTROL
Package: cattv
Version: ${VERSION}
Section: video
Priority: optional
Architecture: ${ARCH}
Installed-Size: ${INSTALLED_KB}
Depends: libc6 (>= 2.17)
Recommends: xdg-utils
Maintainer: 9Soul-Reaper <https://github.com/9Soul-Reaper>
Description: catTV — 喵一下，开播，轻量影视聚合播放器
 本地优先的影视聚合播放器：单文件静态核心 + 内嵌网页界面，
 通过默认浏览器呈现，无需 GTK/WebKit 运行库。
 支持多源聚合、智能字幕、弹幕、直播、播放器锁定与迷你窗口。
CONTROL
cat > "$DEBROOT/DEBIAN/postinst" <<'POST'
#!/bin/sh
set -e
update-desktop-database -q /usr/share/applications >/dev/null 2>&1 || true
gtk-update-icon-cache -q -f /usr/share/icons/hicolor >/dev/null 2>&1 || true
exit 0
POST
chmod 0755 "$DEBROOT/DEBIAN/postinst"
python3 "$ROOT/scripts/make_deb.py" "$DEBROOT" "$DEBOUT"

echo "==> 4/4 done"
ls -lh "$TAROUT" "$DEBOUT"
