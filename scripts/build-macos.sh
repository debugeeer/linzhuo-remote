#!/usr/bin/env bash
set -euo pipefail

VERSION="${VERSION:-1.0.10}"
PUBLIC_KEY="${PUBLIC_KEY:-}"
MANIFEST_URL="${MANIFEST_URL:-https://yl.zj-ai.cn/linzhuo/updates/darwin-universal.json}"
MACOS_ADHOC_BUILD="${MACOS_ADHOC_BUILD:-0}"
MACOS_SIGNING_MODE="${MACOS_SIGNING_MODE:-developer-id}"
if [[ "$MACOS_SIGNING_MODE" == project ]]; then
  if [[ ! "${MACOS_PROJECT_CERT_SHA1:-}" =~ ^[[:xdigit:]]{40}$ || "$MACOS_ADHOC_BUILD" == 1 ]]; then
    echo "Project signing requires MACOS_PROJECT_CERT_SHA1 (40 hex digits) and cannot use ad-hoc signing." >&2
    exit 1
  fi
  if [[ -z "$PUBLIC_KEY" ]]; then
    OUT_DIR="${OUT_DIR:-dist/trial-macos}"
  else
    OUT_DIR="${OUT_DIR:-dist}"
  fi
elif [[ "$MACOS_SIGNING_MODE" != developer-id ]]; then
  echo "Unknown MACOS_SIGNING_MODE: $MACOS_SIGNING_MODE" >&2
  exit 1
elif [[ "$MACOS_ADHOC_BUILD" == 1 ]]; then
  OUT_DIR="${OUT_DIR:-dist/local-macos}"
else
  OUT_DIR="${OUT_DIR:-dist}"
  if [[ ! "${MACOS_TEAM_ID:-}" =~ ^[A-Z0-9]{10}$ ]]; then
    echo "Set MACOS_TEAM_ID to the release team's 10-character Apple Team ID (or MACOS_ADHOC_BUILD=1 for a local build)." >&2
    exit 1
  fi
fi

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

if [[ ! "$VERSION" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo "Invalid VERSION: $VERSION (must be X.Y.Z)" >&2
  exit 1
fi

echo "=== Running macOS go vet & go test ==="
go vet ./...
go test -count=1 ./...

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/linzhuo-macos-build.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT

LDFLAGS="-s -w -X lanremote/internal/update.BuildVersion=${VERSION} -X lanremote/internal/update.ManifestURL=${MANIFEST_URL}"
if [[ -n "$PUBLIC_KEY" ]]; then
  LDFLAGS="${LDFLAGS} -X lanremote/internal/update.PublicKey=${PUBLIC_KEY}"
fi

export MACOSX_DEPLOYMENT_TARGET="12.0"

echo "=== Building darwin/arm64 (CGO_ENABLED=1) ==="
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
  CGO_CFLAGS="-arch arm64 -mmacosx-version-min=12.0" \
  CGO_LDFLAGS="-arch arm64 -mmacosx-version-min=12.0" \
  go build -trimpath -ldflags "$LDFLAGS" -o "$WORK_DIR/Linzhuo-arm64" ./cmd/lanremote-desktop

echo "=== Building darwin/amd64 (CGO_ENABLED=1) ==="
CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 \
  CGO_CFLAGS="-arch x86_64 -mmacosx-version-min=12.0" \
  CGO_LDFLAGS="-arch x86_64 -mmacosx-version-min=12.0" \
  go build -trimpath -ldflags "$LDFLAGS" -o "$WORK_DIR/Linzhuo-amd64" ./cmd/lanremote-desktop

APP_DIR="$WORK_DIR/Linzhuo.app"
mkdir -p "$APP_DIR/Contents/MacOS" "$APP_DIR/Contents/Resources"

echo "=== Creating Universal Mach-O binary ==="
lipo -create -output "$APP_DIR/Contents/MacOS/Linzhuo" \
  "$WORK_DIR/Linzhuo-arm64" "$WORK_DIR/Linzhuo-amd64"
chmod 755 "$APP_DIR/Contents/MacOS/Linzhuo"
lipo -info "$APP_DIR/Contents/MacOS/Linzhuo"
for arch in x86_64 arm64; do
  echo "--- otool -L -arch $arch ---"
  LIBS="$(otool -L -arch "$arch" "$APP_DIR/Contents/MacOS/Linzhuo")"
  echo "$LIBS"
  if echo "$LIBS" | grep -qi "ScreenCaptureKit"; then
    echo "ERROR: $arch slice must not hard-link ScreenCaptureKit (breaks macOS 12.0-12.2)!" >&2
    exit 1
  fi
  MINOS="$(otool -l -arch "$arch" "$APP_DIR/Contents/MacOS/Linzhuo" | awk '/minos/{print $2; exit}')"
  echo "--- $arch minos=$MINOS ---"
  if [[ "$MINOS" != "12.0" ]]; then
    echo "ERROR: $arch minos is $MINOS, expected 12.0!" >&2
    exit 1
  fi
done

echo "=== Generating Linzhuo.icns ==="
ICONSET="$WORK_DIR/Linzhuo.iconset"
mkdir -p "$ICONSET"
SRC_ICON="$REPO_ROOT/assets/brand/linzhuo-app-icon.png"
for sz in 16 32 128 256 512; do
  sips -z "$sz" "$sz" "$SRC_ICON" --out "$ICONSET/icon_${sz}x${sz}.png" >/dev/null
  dbl=$((sz * 2))
  sips -z "$dbl" "$dbl" "$SRC_ICON" --out "$ICONSET/icon_${sz}x${sz}@2x.png" >/dev/null
done
iconutil -c icns "$ICONSET" -o "$APP_DIR/Contents/Resources/Linzhuo.icns"

echo "=== Writing Info.plist ==="
cat > "$APP_DIR/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>zh_CN</string>
	<key>CFBundleDisplayName</key>
	<string>邻桌 Linzhuo</string>
	<key>CFBundleExecutable</key>
	<string>Linzhuo</string>
	<key>CFBundleIconFile</key>
	<string>Linzhuo</string>
	<key>CFBundleIdentifier</key>
	<string>cn.zj-ai.linzhuo</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>邻桌</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>${VERSION}</string>
	<key>CFBundleVersion</key>
	<string>${VERSION}</string>
	<key>LSApplicationCategoryType</key>
	<string>public.app-category.utilities</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSSupportsAutomaticGraphicsSwitching</key>
	<true/>
	<key>NSAppTransportSecurity</key>
	<dict>
		<key>NSAllowsLocalNetworking</key>
		<true/>
	</dict>
	<key>NSMicrophoneUsageDescription</key>
	<string>邻桌 Linzhuo 需要访问麦克风，以便在远程控制时将本机语音输入传给被控电脑。</string>
	<key>NSScreenCaptureUsageDescription</key>
	<string>邻桌 Linzhuo 需要屏幕录制权限，以便在作为被控端时共享本机画面与系统声音。</string>
	<key>NSLocalNetworkUsageDescription</key>
	<string>邻桌 Linzhuo 需要局域网访问权限，以自动发现并直连同一局域网内的其他电脑。</string>
	<key>NSAppleEventsUsageDescription</key>
	<string>邻桌 Linzhuo 需要系统事件权限，以便在安装虚拟声卡驱动或应用内自动更新时请求管理员授权。</string>
</dict>
</plist>
EOF

verify_args=(--verify --deep --strict --all-architectures --verbose=2)
if [[ "$MACOS_ADHOC_BUILD" == 1 ]]; then
  echo "=== Ad-hoc signing local development build ==="
  codesign --force --sign - "$APP_DIR"
else
  if [[ "$MACOS_SIGNING_MODE" == project ]]; then
    echo "=== Signing Linzhuo.app with project certificate $MACOS_PROJECT_CERT_SHA1 ==="
    requirement="identifier \"cn.zj-ai.linzhuo\" and certificate leaf = H\"$MACOS_PROJECT_CERT_SHA1\""
    sign_args=(--timestamp=none --sign "$MACOS_PROJECT_CERT_SHA1" "-r=designated => $requirement")
  else
    echo "=== Signing Linzhuo.app for Apple team $MACOS_TEAM_ID ==="
    sign_args=(--timestamp --sign "${MACOS_SIGNING_IDENTITY:-Developer ID Application:}")
    # Developer ID Application, the production bundle ID and the same team across renewals.
    requirement="identifier \"cn.zj-ai.linzhuo\" and anchor apple generic
      and certificate 1[field.1.2.840.113635.100.6.2.6] exists
      and certificate leaf[field.1.2.840.113635.100.6.1.13] exists
      and certificate leaf[subject.OU] = \"$MACOS_TEAM_ID\""
  fi
  if [[ -n "${MACOS_SIGNING_KEYCHAIN:-}" ]]; then
    sign_args+=(--keychain "$MACOS_SIGNING_KEYCHAIN")
  fi
  codesign --force "${sign_args[@]}" "$APP_DIR"
  verify_args+=("-R=$requirement")
fi
codesign "${verify_args[@]}" "$APP_DIR"
if [[ "$MACOS_SIGNING_MODE" == project ]]; then
  expected_dr="$(csreq -r="$requirement" -t)"
  for arch in x86_64 arm64; do
    embedded_dr="$(codesign -d --architecture "$arch" -r- "$APP_DIR" 2>&1 |
      sed -n 's/^designated => //p' | csreq -r- -t)"
    if [[ "$embedded_dr" != "$expected_dr" ]]; then
      echo "ERROR: $arch has an unexpected designated requirement." >&2
      exit 1
    fi
  done
fi

mkdir -p "$OUT_DIR"
ZIP_OUT="$REPO_ROOT/$OUT_DIR/Linzhuo-${VERSION}-macos-universal.zip"
DMG_OUT="$REPO_ROOT/$OUT_DIR/Linzhuo-${VERSION}-macos-universal.dmg"
rm -f "$ZIP_OUT" "$DMG_OUT"

echo "=== Packaging auto-update ZIP ==="
ditto -ck --keepParent "$APP_DIR" "$ZIP_OUT"

echo "=== Packaging DMG installer ==="
DMG_STAGE="$WORK_DIR/dmg-stage"
mkdir -p "$DMG_STAGE"
cp -R "$APP_DIR" "$DMG_STAGE/Linzhuo.app"
ln -s /Applications "$DMG_STAGE/Applications"
cat > "$DMG_STAGE/首次打开说明.txt" <<'EOF'
邻桌 Linzhuo · macOS 安装与使用说明（macOS 12.0+，Apple Silicon 与 Intel 通用）
================================================================================

1. 将 Linzhuo.app 拖入右侧「Applications（应用程序）」文件夹。

2. 首次打开（开源软件未经过 Apple 付费公证）：
   如果 macOS 提示“无法验证开发者”或“已损坏”，请任选以下一种方式放行（只需执行一次）：
   - 方式 A：打开「系统设置 / 系统偏好设置 → 隐私与安全性」，拉到底部点击「仍要打开」；
   - 方式 B：打开「终端」，执行：
       xattr -cr /Applications/Linzhuo.app

3. 权限与兼容说明：
   - 用 Mac 控制 Windows、Mac 或 Linux 时，如系统询问是否允许邻桌访问本地网络，请点「允许」。
     两端均升级到 v0.9.4 后，在「附近设备」点选 Ubuntu，首次由机主点「允许并记住」，以后直接点选即可连接。
     在 Mac 上仅作为主控时可跳过屏幕录制和辅助功能授权。
   - 当被控端（让其他电脑控这台 Mac）：按应用「设置 → macOS 被控权限」引导，
     勾选「屏幕录制」和「辅助功能」；macOS 12.0-12.2 会自动兼容降级为 AVFoundation 抓屏（系统声音共享需 macOS 13.0+）。
   - 如需在作为被控端时接收对方麦克风说话：在「设置 → 远程语音输入」一键安装 BlackHole 2ch。
EOF

hdiutil create -volname "邻桌 Linzhuo ${VERSION}" \
  -srcfolder "$DMG_STAGE" \
  -fs HFS+ \
  -ov -format UDZO \
  "$DMG_OUT"

echo "=== Build outputs ==="
ls -lh "$ZIP_OUT" "$DMG_OUT"
shasum -a 256 "$ZIP_OUT" "$DMG_OUT"
