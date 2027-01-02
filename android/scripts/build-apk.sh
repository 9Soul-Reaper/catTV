#!/usr/bin/env bash
# Build the Android APK without Android Studio / Gradle.
#
# Required tools:
#   - JDK 17 (javac, jar, keytool)
#   - Android SDK: platforms/android-35/android.jar and build-tools (aapt2, d8, zipalign, apksigner)
#
# Environment overrides:
#   JAVA_HOME         JDK root (bin/javac must exist)
#   ANDROID_SDK_ROOT  Android SDK root (also accepts ANDROID_HOME)
#   ANDROID_JAR       full path to android.jar (default: $ANDROID_SDK_ROOT/platforms/android-35/android.jar)
#   BUILD_TOOLS       full path to a build-tools directory (default: newest under $ANDROID_SDK_ROOT/build-tools)
#   VERSION_NAME      versionName written into the APK (default 1.0.9)
#   VERSION_CODE      versionCode (default 10)
#   KEYSTORE          signing keystore (default android/cattv.keystore, tracked in git)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ANDROID_DIR="$(cd "$HERE/.." && pwd)"
ROOT="$(cd "$ANDROID_DIR/.." && pwd)"
APP="$ANDROID_DIR/app/src/main"
BUILD="$ANDROID_DIR/build"

VERSION_NAME="${VERSION_NAME:-1.0.9}"
VERSION_CODE="${VERSION_CODE:-10}"
KEYSTORE="${KEYSTORE:-$ANDROID_DIR/cattv.keystore}"
KEYSTORE_PASS="${KEYSTORE_PASS:-android}"
KEY_ALIAS="${KEY_ALIAS:-mujian}"

if [ -z "${ANDROID_SDK_ROOT:-}" ]; then ANDROID_SDK_ROOT="${ANDROID_HOME:-}"; fi
if [ -z "${ANDROID_SDK_ROOT:-}" ]; then echo "ANDROID_SDK_ROOT (or ANDROID_HOME) is not set" >&2; exit 1; fi
ANDROID_JAR="${ANDROID_JAR:-$ANDROID_SDK_ROOT/platforms/android-35/android.jar}"
if [ -z "${BUILD_TOOLS:-}" ]; then
  BUILD_TOOLS="$(ls -d "$ANDROID_SDK_ROOT"/build-tools/* 2>/dev/null | sort -V | tail -1)"
fi
if [ ! -f "$ANDROID_JAR" ]; then echo "android.jar not found: $ANDROID_JAR" >&2; exit 1; fi
if [ -z "${BUILD_TOOLS:-}" ] || [ ! -d "$BUILD_TOOLS" ]; then echo "build-tools not found under $ANDROID_SDK_ROOT/build-tools" >&2; exit 1; fi

if [ -n "${JAVA_HOME:-}" ]; then
  if command -v cygpath >/dev/null 2>&1; then JAVA_HOME_POSIX="$(cygpath -u "$JAVA_HOME")"; else JAVA_HOME_POSIX="$JAVA_HOME"; fi
  PATH="$JAVA_HOME_POSIX/bin:$PATH"
  export JAVA_HOME
fi
for t in javac jar keytool; do command -v "$t" >/dev/null || { echo "missing JDK tool: $t" >&2; exit 1; }; done

exe() { if [ -f "$1.bat" ]; then echo "$1.bat"; elif [ -f "$1.exe" ]; then echo "$1.exe"; else echo "$1"; fi; }
AAPT2="$(exe "$BUILD_TOOLS/aapt2")"
D8="$(exe "$BUILD_TOOLS/d8")"
ZIPALIGN="$(exe "$BUILD_TOOLS/zipalign")"
APKSIGNER="$(exe "$BUILD_TOOLS/apksigner")"
PYTHON="$(command -v python3 || command -v python || true)"
if [ -z "$PYTHON" ]; then echo "python3 is required to inject classes.dex into the APK" >&2; exit 1; fi

echo "==> 1/5 sync shared web UI into APK assets"
WEB_SRC="$ROOT/desktop/webui"
WEB_DST="$APP/assets/web"
mkdir -p "$WEB_DST/assets"
cp "$WEB_SRC/index.html" "$WEB_DST/index.html"
for d in css js vendor img; do
  rm -rf "$WEB_DST/assets/$d"
  cp -r "$WEB_SRC/assets/$d" "$WEB_DST/assets/$d"
done
if [ -d "$WEB_SRC/min/assets" ]; then
  cp -r "$WEB_SRC/min/assets/." "$WEB_DST/assets/"
fi
# Android WebView decodes HLS natively; hls.js is desktop-only.
rm -f "$WEB_DST/assets/vendor/hls.min.js"
rmdir "$WEB_DST/assets/vendor" 2>/dev/null || true

echo "==> 2/5 compile Java sources"
rm -rf "$BUILD/classes" "$BUILD/dex" "$BUILD/gen"
mkdir -p "$BUILD/classes" "$BUILD/dex"
SRCS=()
while IFS= read -r -d '' f; do SRCS+=("$f"); done < <(find "$APP/java" -name '*.java' -print0)
javac -encoding UTF-8 -source 8 -target 8 -Xlint:-options \
  -classpath "$ANDROID_JAR" -d "$BUILD/classes" "${SRCS[@]}"

echo "==> 3/5 dex"
(cd "$BUILD/classes" && jar cf "$BUILD/classes.jar" .)
"$D8" --release --min-api 24 --lib "$ANDROID_JAR" --output "$BUILD/dex" "$BUILD/classes.jar"

echo "==> 4/5 aapt2 compile & link"
"$AAPT2" compile --dir "$APP/res" -o "$BUILD/res.zip"
"$AAPT2" link -o "$BUILD/base.apk" -I "$ANDROID_JAR" \
  --manifest "$APP/AndroidManifest.xml" -R "$BUILD/res.zip" \
  --min-sdk-version 24 --target-sdk-version 35 \
  --version-code "$VERSION_CODE" --version-name "$VERSION_NAME" \
  -A "$APP/assets" --auto-add-overlay

"$PYTHON" - "$BUILD/base.apk" "$BUILD/dex/classes.dex" <<'PY'
import shutil, sys, zipfile
apk, dex = sys.argv[1], sys.argv[2]
tmp = apk + ".tmp"
with zipfile.ZipFile(apk, "r") as zin, zipfile.ZipFile(tmp, "w", zipfile.ZIP_DEFLATED) as zout:
    for item in zin.infolist():
        if item.filename == "classes.dex":
            continue
        zi = zipfile.ZipInfo(item.filename, date_time=item.date_time)
        # Keep each entry's original storage method. Android 11+ (targetSdk >= 30)
        # refuses to install when resources.arsc is DEFLATED ("无效安装包"), so it
        # must stay STORED exactly as aapt2 wrote it.
        zi.compress_type = item.compress_type
        zi.external_attr = item.external_attr
        zout.writestr(zi, zin.read(item.filename))
    zi = zipfile.ZipInfo("classes.dex", date_time=(2026, 1, 1, 0, 0, 0))
    zi.compress_type = zipfile.ZIP_DEFLATED
    zout.writestr(zi, open(dex, "rb").read())
shutil.move(tmp, apk)
with zipfile.ZipFile(apk) as z:
    arsc = z.getinfo("resources.arsc")
    if arsc.compress_type != zipfile.ZIP_STORED:
        raise SystemExit("resources.arsc must be uncompressed before signing (Android 11+ requirement)")
PY

echo "==> 5/5 zipalign & sign"
if [ ! -f "$KEYSTORE" ]; then
  echo "signing keystore not found: $KEYSTORE" >&2
  echo "android/cattv.keystore is tracked in git — restore it instead of generating a new key," >&2
  echo "otherwise the APK cannot be installed over an existing catTV install." >&2
  exit 1
fi
"$ZIPALIGN" -f -p 4 "$BUILD/base.apk" "$BUILD/aligned.apk"
"$ZIPALIGN" -c -p 4 "$BUILD/aligned.apk"
OUT="$BUILD/catTV-${VERSION_NAME}-android.apk"
# Sign with v1 + v2 + v3 so Android 7.0 through 15+ (and OEM package
# installers that still require the JAR signature) all accept the APK.
"$APKSIGNER" sign --ks "$KEYSTORE" --ks-pass "pass:$KEYSTORE_PASS" --key-pass "pass:$KEYSTORE_PASS" \
  --ks-key-alias "$KEY_ALIAS" \
  --v1-signing-enabled true --v2-signing-enabled true --v3-signing-enabled true \
  --min-sdk-version 24 --out "$OUT" "$BUILD/aligned.apk"
"$APKSIGNER" verify --verbose --print-certs "$OUT" | head -12
ls -lh "$OUT"
echo "APK ready: $OUT"
