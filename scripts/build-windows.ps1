param(
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [Parameter(Mandatory)]
    [string]$Version,
    [ValidateSet('amd64', '386')]
    [string]$Arch = 'amd64',
    [string]$Output = 'dist/Linzhuo.exe',
    [string]$ManifestURL = '',
    [string]$ServiceManifestURL = '',
    [string]$PublicKey = '',
    [ValidateSet('trial', 'diagnostic', 'release')]
    [string]$BuildKind = 'release',
    [switch]$DesktopInstall,
    [switch]$ResumeDesktop,
    [switch]$CurtainTrial
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$buildId = "$BuildKind-archive"
if ((Test-Path -LiteralPath (Join-Path $repo '.git')) -and (Get-Command git -ErrorAction SilentlyContinue)) {
    $revision = git -C $repo rev-parse --short=12 HEAD
    if ($LASTEXITCODE -ne 0 -or $revision -notmatch '^[0-9a-f]{12,40}$') { throw 'Could not identify source revision.' }
    $buildId = "$BuildKind-$revision"
    $changes = git -C $repo status --porcelain -- cmd internal assets scripts go.mod go.sum
    if ($LASTEXITCODE -ne 0) { throw 'Could not check source status.' }
    if ($changes) { $buildId += '-dirty' }
}
if ($ResumeDesktop) {
    if ($BuildKind -eq 'diagnostic' -or $DesktopInstall) { throw 'Cannot combine desktop resume with diagnostics or desktop repair.' }
    $buildId += '-resume'
}
if ($DesktopInstall) {
    if ($BuildKind -ne 'trial') { throw 'Desktop repair requires an explicit trial build.' }
    $buildId += '-desktop-install'
}
if ($CurtainTrial) {
    if ($BuildKind -ne 'trial') { throw 'Curtain preview requires an explicit trial build.' }
    $buildId += '-curtain'
}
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
if ($ResumeDesktop -and !$PublicKey) { throw 'Desktop resume requires a configured update verification key.' }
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
        --file-description "邻桌 Linzhuo · 开源局域网远控 [$buildId]" --product-name 'Linzhuo' --original-filename 'Linzhuo.exe'
    if ($LASTEXITCODE -ne 0) { throw 'Could not build Windows icon and version resources.' }
    $outputPath = [IO.Path]::GetFullPath($Output)
    New-Item -Path ([IO.Path]::GetDirectoryName($outputPath)) -ItemType Directory -Force | Out-Null
    $flags = "-H=windowsgui -s -w -X lanremote/internal/update.BuildVersion=$Version -X lanremote/internal/update.ManifestURL=$ManifestURL -X lanremote/internal/update.ServiceManifestURL=$ServiceManifestURL"
    $flags += " -X lanremote/internal/update.BuildID=$buildId"
    if ($ResumeDesktop) { $flags += " -X main.desktopInstall=resume" }
    if ($DesktopInstall) { $flags += " -X main.desktopInstall=once" }
    if ($PublicKey -ne '') { $flags += " -X lanremote/internal/update.PublicKey=$PublicKey" }
    $extraTags = @()
    if ($BuildKind -eq 'trial') { $extraTags = @('-tags=relaytrial') }
    if ($CurtainTrial) { $extraTags = @('-tags=relaytrial,curtaintrial') }
    & go build @extraTags -trimpath -ldflags $flags -o $outputPath ./cmd/lanremote-desktop
    if ($LASTEXITCODE -ne 0) { throw 'Linzhuo build failed.' }
    $exe = Get-Item -LiteralPath $outputPath
    if ($exe.VersionInfo.FileVersion -ne "$Version.0" -or $exe.VersionInfo.ProductVersion -ne "$Version.0" -or
        !$exe.VersionInfo.FileDescription.Contains("[$buildId]")) { throw 'Windows build metadata mismatch.' }
    $exe
} finally {
    if (Test-Path -LiteralPath $resource) { Remove-Item -LiteralPath $resource }
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $savedOS, $savedArch, $savedCGO
    Pop-Location
}
