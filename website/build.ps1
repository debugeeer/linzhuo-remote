param(
    [string]$Output = 'dist/linzhuo-website',
    [string]$MirrorOutput = 'dist/linzhuo-mirror'
)

$ErrorActionPreference = 'Stop'
$outputPath = [IO.Path]::GetFullPath($Output)
$brand = Join-Path $PSScriptRoot '../assets/brand'
$siteAssets = Join-Path $outputPath 'assets'
New-Item -ItemType Directory -Path $siteAssets -Force | Out-Null

$html = Join-Path $PSScriptRoot 'index.html'
$font = Join-Path $brand 'Yongle-SCCommon.ttf'
$stylesheet = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'styles.css') -Raw -Encoding utf8
$wordmarkFont = [IO.Path]::GetTempFileName()
try {
    # Embed just the wordmark glyphs in the stylesheet so the page needs no font request.
    & python -m fontTools.subset $font '--text=邻桌 Linzhuo' '--name-IDs=*' '--flavor=woff2' "--output-file=$wordmarkFont"
    if ($LASTEXITCODE -ne 0) { throw 'Could not build the wordmark font. Install Python packages fonttools and brotli.' }
    $encodedFont = [Convert]::ToBase64String([IO.File]::ReadAllBytes($wordmarkFont))
    $stylesheet.Replace('__YONGLE_WORDMARK__', $encodedFont) | Set-Content -LiteralPath (Join-Path $outputPath 'styles.css') -Encoding utf8
} finally {
    Remove-Item -LiteralPath $wordmarkFont
}

$resizeImage = @'
from pathlib import Path
from PIL import Image
import sys

source, output = map(Path, sys.argv[1:])
name = 'linzhuo-app-icon.png'
with Image.open(source / name) as image:
    image.thumbnail((256, 256), Image.Resampling.LANCZOS)
    image.save(output / name, optimize=True)
'@
& python -c $resizeImage $brand $siteAssets
if ($LASTEXITCODE -ne 0) { throw 'Could not resize the site artwork. Install the Python package Pillow.' }

# Copy website poster artworks if present
$webAssets = Join-Path $PSScriptRoot 'assets'
if (Test-Path -LiteralPath $webAssets) {
    Get-ChildItem -LiteralPath $webAssets -File | ForEach-Object {
        Copy-Item -LiteralPath $_.FullName -Destination $siteAssets -Force
    }
}

Copy-Item -LiteralPath $html -Destination $outputPath -Force

# Simplified Chinese site + localized offline page
$zhPath = Join-Path $outputPath 'zh'
New-Item -ItemType Directory -Path $zhPath -Force | Out-Null
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'zh/index.html') -Destination $zhPath -Force
$zhOfflinePath = Join-Path $zhPath 'offline'
New-Item -ItemType Directory -Path $zhOfflinePath -Force | Out-Null
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'zh/offline/index.html') -Destination $zhOfflinePath -Force

# Legacy /en/ redirect stub so existing bookmarks keep working
$enPath = Join-Path $outputPath 'en'
New-Item -ItemType Directory -Path $enPath -Force | Out-Null
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'en/index.html') -Destination $enPath -Force

# Default English offline bundle page & shared sources page
$offlinePath = Join-Path $outputPath 'offline'
New-Item -ItemType Directory -Path $offlinePath -Force | Out-Null
foreach ($file in 'index.html', 'offline.css', 'sources.html') {
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot "offline/$file") -Destination $offlinePath -Force
}

Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'platforms.js') -Destination $outputPath -Force
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'robots.txt') -Destination $outputPath -Force
Copy-Item -LiteralPath (Join-Path $brand 'OFL-Yongle.txt') -Destination $siteAssets -Force
foreach ($oldAsset in 'Yongle-SCCommon.woff2', 'linzhuo-logo.png', 'connected-devices.webp') {
    [IO.File]::Delete((Join-Path $siteAssets $oldAsset))
}
Get-Item -LiteralPath (Join-Path $outputPath 'index.html')

$mirrorPath = [IO.Path]::GetFullPath($MirrorOutput)
New-Item -ItemType Directory -Path $mirrorPath -Force | Out-Null
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'mirror/index.html') -Destination $mirrorPath -Force
Get-Item -LiteralPath (Join-Path $mirrorPath 'index.html')
