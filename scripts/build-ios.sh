#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IOS_ROOT="$REPO_ROOT/ios"
OUT_DIR="${OUT_DIR:-$REPO_ROOT/dist}"
VERSION="${VERSION:-0.1.2}"
BUILD_NUMBER="${BUILD_NUMBER:-3}"
BUNDLE_ID="${BUNDLE_ID:-cn.zj-ai.linzhuo}"
RUN_TESTS="${RUN_TESTS:-1}"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "build-ios.sh requires macOS with Xcode installed." >&2
  exit 1
fi

for cmd in xcodegen xcodebuild zip python3; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "Missing required tool: $cmd" >&2
    exit 1
  fi
done

bash "$REPO_ROOT/scripts/prepare-ios.sh" "$IOS_ROOT"

pushd "$IOS_ROOT" >/dev/null
xcodegen generate --spec project.yml
popd >/dev/null

DERIVED="$(mktemp -d "${TMPDIR:-/tmp}/linzhuo-ios-build.XXXXXX")"
trap 'rm -rf "$DERIVED"' EXIT

if [[ "$RUN_TESTS" == "1" ]]; then
  SIM_ID="$(python3 - <<'PY'
import json, subprocess, sys

raw = subprocess.check_output(["xcrun", "simctl", "list", "devices", "available", "-j"], text=True)
data = json.loads(raw)
best = None
for runtime, devices in sorted(data.get("devices", {}).items(), reverse=True):
    if "SimRuntime.iOS" not in runtime:
        continue
    for d in devices:
        if d.get("isAvailable") and "iPhone" in d.get("name", ""):
            best = d["udid"]
            break
    if best:
        break
if not best:
    sys.exit("No available iOS Simulator iPhone device found.")
print(best)
PY
)"
  echo "Running LinzhuoTests on iOS Simulator ($SIM_ID)..."
  xcodebuild test \
    -project "$IOS_ROOT/Linzhuo.xcodeproj" \
    -scheme Linzhuo \
    -destination "platform=iOS Simulator,id=$SIM_ID" \
    -derivedDataPath "$DERIVED/sim" \
    MARKETING_VERSION="$VERSION" \
    CURRENT_PROJECT_VERSION="$BUILD_NUMBER" \
    PRODUCT_BUNDLE_IDENTIFIER="$BUNDLE_ID" \
    CODE_SIGNING_ALLOWED=NO \
    CODE_SIGNING_REQUIRED=NO \
    CODE_SIGN_IDENTITY=""
fi

echo "Building unsigned Release iphoneos app (arm64)..."
xcodebuild build \
  -project "$IOS_ROOT/Linzhuo.xcodeproj" \
  -scheme Linzhuo \
  -configuration Release \
  -sdk iphoneos \
  -arch arm64 \
  -derivedDataPath "$DERIVED/device" \
  MARKETING_VERSION="$VERSION" \
  CURRENT_PROJECT_VERSION="$BUILD_NUMBER" \
  PRODUCT_BUNDLE_IDENTIFIER="$BUNDLE_ID" \
  CODE_SIGNING_ALLOWED=NO \
  CODE_SIGNING_REQUIRED=NO \
  CODE_SIGN_IDENTITY=""

APP_PATH="$DERIVED/device/Build/Products/Release-iphoneos/Linzhuo.app"
if [[ ! -d "$APP_PATH" ]]; then
  echo "Built app bundle not found at $APP_PATH" >&2
  exit 1
fi
if [[ ! -f "$APP_PATH/viewer/index.html" ]]; then
  echo "Viewer assets missing from built app bundle." >&2
  exit 1
fi

# Both IPAs copy this bundle. Check the processed plist before either is signed.
python3 - "$APP_PATH/Info.plist" "$VERSION" "$BUILD_NUMBER" "$BUNDLE_ID" <<'PY'
import plistlib
import sys

path, version, build_number, bundle_id = sys.argv[1:]
with open(path, "rb") as f:
    info = plistlib.load(f)
for key, expected in {
    "CFBundleShortVersionString": version,
    "CFBundleVersion": build_number,
    "CFBundleIdentifier": bundle_id,
    "CFBundleDisplayName": "邻桌",
}.items():
    if info.get(key) != expected:
        raise SystemExit(f"Invalid {key}: expected {expected!r}, got {info.get(key)!r}")
scenes = info.get("UIApplicationSceneManifest", {}).get("UISceneConfigurations", {})
if not any(scene.get("UISceneDelegateClassName") == "Linzhuo.SceneDelegate"
           for scene in scenes.get("UIWindowSceneSessionRoleApplication", [])):
    raise SystemExit("Missing app scene delegate")
if not info.get("NSLocalNetworkUsageDescription") or not info.get("NSAppTransportSecurity", {}).get("NSAllowsLocalNetworking"):
    raise SystemExit("Missing local network settings")
if not any("lanremote" in item.get("CFBundleURLSchemes", []) for item in info.get("CFBundleURLTypes", [])):
    raise SystemExit("Missing lanremote URL scheme")
if "UILaunchScreen" not in info:
    raise SystemExit("Missing launch screen")
PY

mkdir -p "$OUT_DIR"

# 1. Clean unsigned IPA for Sideloadly / AltStore / re-signing (no restricted multicast entitlement)
STAGE_SIDELOAD="$DERIVED/stage-sideload"
mkdir -p "$STAGE_SIDELOAD/Payload"
cp -R "$APP_PATH" "$STAGE_SIDELOAD/Payload/Linzhuo.app"
rm -rf "$STAGE_SIDELOAD/Payload/Linzhuo.app/_CodeSignature"
SIDELOAD_IPA="$OUT_DIR/Linzhuo-$VERSION-ios-sideload.ipa"
rm -f "$SIDELOAD_IPA"
(cd "$STAGE_SIDELOAD" && zip -qry "$SIDELOAD_IPA" Payload)

# 2. TrollStore IPA (fakesigned with multicast networking entitlement for LAN UDP 48732 discovery)
STAGE_TS="$DERIVED/stage-trollstore"
mkdir -p "$STAGE_TS/Payload"
cp -R "$APP_PATH" "$STAGE_TS/Payload/Linzhuo.app"
rm -rf "$STAGE_TS/Payload/Linzhuo.app/_CodeSignature"
TS_ENTITLEMENTS="$IOS_ROOT/Entitlements/Linzhuo-TrollStore.entitlements"
if command -v ldid >/dev/null 2>&1; then
  echo "Signing TrollStore IPA with ldid and multicast entitlement..."
  ldid -S"$TS_ENTITLEMENTS" "$STAGE_TS/Payload/Linzhuo.app/Linzhuo"
else
  echo "ldid not found; falling back to ad-hoc codesign with multicast entitlement..."
  codesign --force --sign - --entitlements "$TS_ENTITLEMENTS" "$STAGE_TS/Payload/Linzhuo.app"
fi

# Verify multicast entitlement is embedded in the TrollStore binary
codesign -d --entitlements - "$STAGE_TS/Payload/Linzhuo.app/Linzhuo" 2>&1 | grep -q "com.apple.developer.networking.multicast"

TS_IPA="$OUT_DIR/Linzhuo-$VERSION-ios-trollstore.ipa"
rm -f "$TS_IPA"
(cd "$STAGE_TS" && zip -qry "$TS_IPA" Payload)

echo "Built iOS IPA artifacts:"
shasum -a 256 "$TS_IPA" "$SIDELOAD_IPA"
