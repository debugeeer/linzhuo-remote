param(
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Version = '1.0.10',
    [ValidateSet('amd64', '386')]
    [string]$Arch = 'amd64',
    [string]$Output = 'dist/Linzhuo.exe',
    [string]$ManifestURL = '',
    [string]$ServiceManifestURL = '',
    [string]$PublicKey = ''
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
if ($ManifestURL -eq '') { $ManifestURL = "https://yl.zj-ai.cn/linzhuo/updates/windows-$Arch.json" }
if ($ServiceManifestURL -eq '') { $ServiceManifestURL = "https://yl.zj-ai.cn/linzhuo/updates/windows-$Arch-service.json" }
if ($ManifestURL -notmatch '^https://[^\s]+$') { throw 'ManifestURL must be an HTTPS URL without spaces.' }
if ($ServiceManifestURL -notmatch '^https://[^\s]+$') { throw 'ServiceManifestURL must be an HTTPS URL without spaces.' }
if ($PublicKey -eq '') {
    $defaultKey = Join-Path $env:LOCALAPPDATA 'LinzhuoRelease/ed25519.pem'
    if (Test-Path -LiteralPath $defaultKey -PathType Leaf) {
        $PublicKey = (& go run ./cmd/linzhuo-release public-key -key $defaultKey).Trim()
        if ($LASTEXITCODE -ne 0) { throw 'Could not read public key from local LinzhuoRelease key.' }
    }
}
if ($PublicKey -ne '' -and [Convert]::FromBase64String($PublicKey).Length -ne 32) {
    throw 'PublicKey must encode a 32-byte Ed25519 key.'
}
$resourcePrefix = Join-Path $repo 'cmd/lanremote-desktop/rsrc'
$resource = $resourcePrefix + "_windows_$Arch.syso"
if (Test-Path -LiteralPath $resource) { throw "Move the existing generated resource out of the build: $resource" }
$savedOS, $savedArch, $savedCGO = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
Push-Location $repo
try {
    $env:GOOS = 'windows'
    $env:GOARCH = $Arch
    $env:CGO_ENABLED = '0'
    & go run github.com/tc-hib/go-winres@v0.3.3 simply --arch $Arch --out $resourcePrefix --manifest gui `
        --icon 'assets/brand/linzhuo.ico' --file-version "$Version.0" --product-version "$Version.0" `
        --file-description '邻桌 Linzhuo · 开源局域网远控' --product-name 'Linzhuo' --original-filename 'Linzhuo.exe'
    if ($LASTEXITCODE -ne 0) { throw 'Could not build Windows icon and version resources.' }
    $outputPath = [IO.Path]::GetFullPath($Output)
    New-Item -Path ([IO.Path]::GetDirectoryName($outputPath)) -ItemType Directory -Force | Out-Null
    $flags = "-H=windowsgui -s -w -X lanremote/internal/update.BuildVersion=$Version -X lanremote/internal/update.ManifestURL=$ManifestURL -X lanremote/internal/update.ServiceManifestURL=$ServiceManifestURL"
    if ($PublicKey -ne '') { $flags += " -X lanremote/internal/update.PublicKey=$PublicKey" }
    & go build -trimpath -ldflags $flags -o $outputPath ./cmd/lanremote-desktop
    if ($LASTEXITCODE -ne 0) { throw 'Linzhuo build failed.' }
    Get-Item -LiteralPath $outputPath
} finally {
    if (Test-Path -LiteralPath $resource) { Remove-Item -LiteralPath $resource }
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $savedOS, $savedArch, $savedCGO
    Pop-Location
}
