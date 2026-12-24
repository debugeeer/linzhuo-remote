#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IOS_ROOT="${1:-$REPO_ROOT/ios}"
VIEWER_SRC="$REPO_ROOT/internal/viewer/web"
BUNDLE_DIR="$IOS_ROOT/Resources/viewer"
BRAND_DIR="$BUNDLE_DIR/brand"
ICON_DIR="$IOS_ROOT/Resources/Assets.xcassets/AppIcon.appiconset"

rm -rf "$BUNDLE_DIR"
mkdir -p "$BUNDLE_DIR" "$BRAND_DIR" "$ICON_DIR"

cp "$VIEWER_SRC"/* "$BUNDLE_DIR/"
for name in bridge.js ios.js ios.css; do
  if [[ ! -f "$IOS_ROOT/web/$name" ]]; then
    echo "Missing iOS web asset: $IOS_ROOT/web/$name" >&2
    exit 1
  fi
  cp "$IOS_ROOT/web/$name" "$BUNDLE_DIR/$name"
done

for name in linzhuo-app-icon.png Yongle-SCCommon.ttf OFL-Yongle.txt; do
  cp "$REPO_ROOT/assets/brand/$name" "$BRAND_DIR/$name"
done

# Generate opaque 1024x1024 AppIcon PNG on macOS (or fall back to direct copy on non-macOS)
ICON_SRC="$BRAND_DIR/linzhuo-app-icon.png"
ICON_DST="$ICON_DIR/AppIcon-1024.png"
if command -v python3 >/dev/null 2>&1 && python3 -c "import PIL" >/dev/null 2>&1; then
  python3 - "$ICON_SRC" "$ICON_DST" <<'PY'
import sys
from PIL import Image

src, dst = sys.argv[1], sys.argv[2]
im = Image.open(src).convert("RGBA").resize((1024, 1024), Image.Resampling.LANCZOS)
bg = Image.new("RGB", (1024, 1024), (13, 18, 28))
bg.paste(im, (0, 0), im)
bg.save(dst, "PNG")
PY
elif command -v sips >/dev/null 2>&1; then
  cp "$ICON_SRC" "$ICON_DST"
  sips -z 1024 1024 -s format png "$ICON_DST" >/dev/null
else
  cp "$ICON_SRC" "$ICON_DST"
fi

python3 - "$VIEWER_SRC/index.html" "$BUNDLE_DIR/index.html" <<'PY'
import re
import sys

src, dst = sys.argv[1], sys.argv[2]
with open(src, "r", encoding="utf-8") as f:
    html = f.read()

if "<head>" not in html or "</head>" not in html:
    raise SystemExit("Viewer index.html has no head element.")

html = html.replace(
    '<meta name="viewport" content="width=device-width, initial-scale=1">',
    '<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no, viewport-fit=cover">',
    1,
)
html = html.replace("<head>", '<head><script src="/bridge.js"></script>', 1)
html = html.replace(
    "</head>",
    '  <link rel="stylesheet" href="/ios.css">\n  <script type="module" src="/ios.js"></script>\n</head>',
    1,
)
html, count = re.subn(r"<body(?=[\s>])", '<body data-platform="ios"', html, count=1)
if count != 1:
    raise SystemExit("Viewer index.html has no opening body tag.")

with open(dst, "w", encoding="utf-8", newline="\n") as f:
    f.write(html)
PY

echo "Prepared iOS viewer assets at $BUNDLE_DIR"
