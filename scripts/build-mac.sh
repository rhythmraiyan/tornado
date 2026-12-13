#!/usr/bin/env bash
# Builds Tornado for macOS:  dist/Tornado.app and dist/Tornado-<version>-mac.dmg
# One universal app for Apple silicon and Intel Macs, macOS 11 or later.
# Requirements: a Mac with Go 1.24+ and Xcode command line tools (xcode-select --install).
# Usage:  scripts/build-mac.sh [version] [--skip-tools]
set -euo pipefail
VERSION="${1:-2.2.0}"
SKIP_TOOLS=""
[[ "${2:-}" == "--skip-tools" ]] && SKIP_TOOLS=1
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
APP="$DIST/Tornado.app"
CACHE="$ROOT/.cache/mac"
rm -rf "$DIST"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources/bin" "$APP/Contents/Resources/extension" "$CACHE"

echo "== Tornado (arm64 + x86_64)"
export CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=11.0
export CGO_CFLAGS="-mmacosx-version-min=11.0" CGO_LDFLAGS="-mmacosx-version-min=11.0"
cd "$ROOT/app"
go mod tidy
for arch in arm64 amd64; do
  GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.AppVersion=$VERSION" -o "$CACHE/tornado-$arch" .
done
lipo -create -output "$APP/Contents/MacOS/Tornado" "$CACHE/tornado-arm64" "$CACHE/tornado-amd64"
cd "$ROOT"

echo "== browser extensions"
# Browsers only accept 1-4 dot-separated numbers as an extension version, so a dev build
# like "2.2.0-dev.10" becomes "2.2.0.10"; the full version is kept in version_name (Chrome/Edge).
EXT_VERSION="$(printf '%s' "$VERSION" | grep -oE '[0-9]+' | head -4 | sed 's/^0*\([0-9]\)/\1/' | paste -sd. -)"
[[ "$EXT_VERSION" =~ ^[0-9]+(\.[0-9]+){0,3}$ ]] || { echo "can't make an extension version from '$VERSION'"; exit 1; }
for b in chrome-edge:manifest.chrome.json firefox:manifest.firefox.json; do
  name="${b%%:*}"; manifest="${b#*:}"
  d="$APP/Contents/Resources/extension/$name"
  mkdir -p "$d/icons"
  cp "$ROOT"/extension/src/* "$d/"
  cp "$ROOT"/extension/icons/* "$d/icons/"
  python3 - "$ROOT/extension/$manifest" "$d/manifest.json" "$EXT_VERSION" "$VERSION" "$name" <<'PY'
import json, sys
src, dst, ext, full, name = sys.argv[1:]
m = json.load(open(src, encoding="utf-8"))
m["version"] = ext
if name == "chrome-edge" and ext != full:
    m["version_name"] = full
json.dump(m, open(dst, "w", encoding="utf-8"), indent=2, ensure_ascii=False)
PY
done

if [[ -z "$SKIP_TOOLS" ]]; then
  echo "== video tools (yt-dlp, Deno, FFmpeg)"
  BIN="$APP/Contents/Resources/bin"
  fetch() { [[ -s "$2" ]] || curl -fsSL --retry 3 -o "$2" "$1"; }
  curl -fsSL --retry 3 -o "$BIN/yt-dlp" "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp_macos"
  for a in aarch64 x86_64; do
    fetch "https://github.com/denoland/deno/releases/latest/download/deno-$a-apple-darwin.zip" "$CACHE/deno-$a.zip"
    rm -rf "$CACHE/deno-$a" && mkdir -p "$CACHE/deno-$a" && unzip -q -o "$CACHE/deno-$a.zip" -d "$CACHE/deno-$a"
  done
  lipo -create -output "$BIN/deno" "$CACHE/deno-aarch64/deno" "$CACHE/deno-x86_64/deno"
  for a in arm64 x64; do
    fetch "https://github.com/eugeneware/ffmpeg-static/releases/download/b6.1.1/ffmpeg-darwin-$a.gz" "$CACHE/ffmpeg-$a.gz"
    gunzip -c "$CACHE/ffmpeg-$a.gz" > "$CACHE/ffmpeg-$a"
  done
  lipo -create -output "$BIN/ffmpeg" "$CACHE/ffmpeg-arm64" "$CACHE/ffmpeg-x64"
  chmod 755 "$BIN"/*
fi
cp "$ROOT/NOTICES.txt" "$ROOT/LICENSE" "$APP/Contents/Resources/"

echo "== icon"
ICONSET="$CACHE/Tornado.iconset"
rm -rf "$ICONSET" && mkdir -p "$ICONSET"
for s in 16 32 128 256 512; do
  sips -z $s $s "$ROOT/app/ui/icon.png" --out "$ICONSET/icon_${s}x${s}.png" >/dev/null
  d=$((s * 2)); [[ $d -le 512 ]] && sips -z $d $d "$ROOT/app/ui/icon.png" --out "$ICONSET/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$ICONSET" -o "$APP/Contents/Resources/Tornado.icns"

cat > "$APP/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>Tornado</string>
  <key>CFBundleDisplayName</key><string>Tornado</string>
  <key>CFBundleIdentifier</key><string>app.tornado.Tornado</string>
  <key>CFBundleExecutable</key><string>Tornado</string>
  <key>CFBundleIconFile</key><string>Tornado</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$(printf '%s' "$EXT_VERSION" | cut -d. -f1-3)</string>
  <key>CFBundleVersion</key><string>$VERSION</string>
  <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
  <key>LSMinimumSystemVersion</key><string>11.0</string>
  <key>LSApplicationCategoryType</key><string>public.app-category.utilities</string>
  <key>NSHighResolutionCapable</key><true/>
  <key>NSHumanReadableCopyright</key><string>Free and open source. See LICENSE.</string>
  <key>NSAppTransportSecurity</key>
  <dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict>
</plist>
PLIST

echo "== signing (ad hoc)"
# Without an Apple Developer ID the app is signed ad hoc: Apple silicon requires a signature,
# and the first launch needs right-click > Open (see README). With a Developer ID, set
# MAC_SIGN_ID="Developer ID Application: …" to sign for Gatekeeper; then notarize the DMG.
SIGN_ID="${MAC_SIGN_ID:--}"
OPTS=(--force --sign "$SIGN_ID")
[[ "$SIGN_ID" != "-" ]] && OPTS+=(--options runtime --timestamp)
for f in "$APP/Contents/Resources/bin"/*; do [[ -f "$f" ]] && codesign "${OPTS[@]}" "$f"; done
codesign "${OPTS[@]}" "$APP"
codesign --verify --deep --strict "$APP"

echo "== disk image"
STAGE="$CACHE/dmg"
rm -rf "$STAGE" && mkdir -p "$STAGE"
cp -R "$APP" "$STAGE/"
ln -s /Applications "$STAGE/Applications"
DMG="$DIST/Tornado-$VERSION-mac.dmg"
hdiutil create -quiet -volname "Tornado" -srcfolder "$STAGE" -fs HFS+ -format UDZO -ov "$DMG"
(cd "$DIST" && shasum -a 256 "Tornado-$VERSION-mac.dmg" > SHA256SUMS-mac.txt)
echo "Done -> $DIST"
ls -l "$DIST"
