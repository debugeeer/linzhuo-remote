param([string]$Project = (Join-Path $PSScriptRoot '../ios'))

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$projectRoot = (Resolve-Path -LiteralPath $Project).Path
$viewer = Join-Path $repo 'internal/viewer/web'
$bundle = Join-Path $projectRoot 'Resources/viewer'
$brand = Join-Path $bundle 'brand'
$iconDir = Join-Path $projectRoot 'Resources/Assets.xcassets/AppIcon.appiconset'

if (Test-Path -LiteralPath $bundle) {
    Remove-Item -LiteralPath $bundle -Recurse -Force
}
$null = New-Item -ItemType Directory -Path $bundle,$brand,$iconDir -Force

Get-ChildItem -LiteralPath $viewer -File | ForEach-Object {
    Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $bundle $_.Name) -Force
}
foreach ($name in 'bridge.js','ios.js','ios.css') {
    $src = Join-Path $projectRoot "web/$name"
    if (!(Test-Path -LiteralPath $src -PathType Leaf)) {
        throw "Missing iOS web asset: $src"
    }
    Copy-Item -LiteralPath $src -Destination (Join-Path $bundle $name) -Force
}
foreach ($name in 'linzhuo-app-icon.png','Yongle-SCCommon.ttf','OFL-Yongle.txt') {
    Copy-Item -LiteralPath (Join-Path $repo "assets/brand/$name") -Destination (Join-Path $brand $name) -Force
}
Copy-Item -LiteralPath (Join-Path $brand 'linzhuo-app-icon.png') -Destination (Join-Path $iconDir 'AppIcon-1024.png') -Force

$html = [IO.File]::ReadAllText((Join-Path $viewer 'index.html'))
if (!$html.Contains('<head>') -or !$html.Contains('</head>')) {
    throw 'Viewer index.html has no head element.'
}
$viewportPattern = '<meta name="viewport" content="width=device-width, initial-scale=1">'
$iosViewport = '<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1, user-scalable=no, viewport-fit=cover">'
if ($html.Contains($viewportPattern)) {
    $html = $html.Replace($viewportPattern, $iosViewport)
}
$tail = @'
  <link rel="stylesheet" href="/ios.css">
  <script type="module" src="/ios.js"></script>
</head>
'@
$html = $html.Replace('<head>', '<head><script src="/bridge.js"></script>').Replace('</head>', $tail)
$bodyTag = [regex]'<body(?=[\s>])'
if (!$bodyTag.IsMatch($html)) {
    throw 'Viewer index.html has no opening body tag.'
}
$html = $bodyTag.Replace($html, '<body data-platform="ios"', 1)
[IO.File]::WriteAllText((Join-Path $bundle 'index.html'), $html, [Text.UTF8Encoding]::new($false))
Write-Output "Prepared iOS viewer assets at $bundle"
