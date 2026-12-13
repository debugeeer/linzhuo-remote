[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Version,
    [string]$Notes = '局域网 Beta 试装版',
    [string]$KeyPath = "$env:LOCALAPPDATA\LinzhuoRelease\ed25519.pem",
    [string]$CompilerPath = 'C:\Users\王一\Documents\code\local-remote\dist\tools\innosetup-6.7.4\compiler\ISCC.exe',
    [string]$OriginHost = 'root@123.57.178.153',
    [switch]$IncludeX86,
    [switch]$SkipUpload
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
if (!(Test-Path -LiteralPath $KeyPath -PathType Leaf)) {
    throw "Missing Ed25519 signing key: $KeyPath"
}

$outDir = Join-Path $repo "dist\beta-$Version"
$updatesDir = Join-Path $outDir 'updates\beta'
$downloadsDir = Join-Path $outDir 'downloads'
New-Item -ItemType Directory -Path $updatesDir, $downloadsDir -Force | Out-Null

$arches = @('amd64')
if ($IncludeX86) { $arches += '386' }

Push-Location $repo
try {
    foreach ($arch in $arches) {
        $archLabel = if ($arch -eq '386') { 'x86' } else { 'x64' }
        $pkgDir = Join-Path $outDir "pkg-$archLabel"
        $binPath = Join-Path $pkgDir 'Linzhuo.exe'
        & .\scripts\build-windows.ps1 -Version $Version -Arch $arch -Output $binPath
        if ($LASTEXITCODE -ne 0) { throw "build-windows.ps1 ($arch) failed" }

        & .\scripts\build-installer.ps1 -Version $Version -Arch $arch -PackageDir $pkgDir -OutputDirectory $downloadsDir -CompilerPath $CompilerPath
        if ($LASTEXITCODE -ne 0) { throw "build-installer.ps1 ($arch) failed" }

        $portableName = "Linzhuo-$Version-beta-windows-$archLabel.exe"
        $setupSrc = Join-Path $downloadsDir "Linzhuo-$Version-windows-$archLabel-setup.exe"
        $setupName = "Linzhuo-$Version-beta-windows-$archLabel-setup.exe"
        $setupDst = Join-Path $downloadsDir $setupName
        Move-Item -LiteralPath $setupSrc -Destination $setupDst -Force
        Copy-Item -LiteralPath $binPath -Destination (Join-Path $downloadsDir $portableName) -Force

        & go run ./cmd/linzhuo-release sign `
            -key $KeyPath `
            -version $Version `
            -artifact $setupDst `
            -url "https://yl.zj-ai.cn/linzhuo/downloads/$setupName" `
            -notes $Notes `
            -out (Join-Path $updatesDir "windows-$arch.json")
        if ($LASTEXITCODE -ne 0) { throw "sign desktop beta manifest ($arch) failed" }

        & go run ./cmd/linzhuo-release sign `
            -key $KeyPath `
            -version $Version `
            -artifact (Join-Path $downloadsDir $portableName) `
            -url "https://yl.zj-ai.cn/linzhuo/downloads/$portableName" `
            -notes $Notes `
            -out (Join-Path $updatesDir "windows-$arch-service.json")
        if ($LASTEXITCODE -ne 0) { throw "sign service beta manifest ($arch) failed" }
    }
} finally {
    Pop-Location
}

Write-Output "Built signed Beta artifacts in $outDir"
Get-ChildItem $updatesDir -File | Select-Object Name, Length | Format-Table -AutoSize
Get-ChildItem $downloadsDir -File | Select-Object Name, Length | Format-Table -AutoSize

if ($SkipUpload) {
    Write-Output 'SkipUpload specified; not uploading to origin.'
    return
}

$tarPath = Join-Path $outDir "beta-$Version.tar"
& tar -cf $tarPath -C $outDir downloads updates
if ($LASTEXITCODE -ne 0) { throw 'Failed to create beta tar archive' }

& scp $tarPath "${OriginHost}:/var/tmp/beta-$Version.tar"
if ($LASTEXITCODE -ne 0) { throw 'Failed to upload beta tar to origin' }

$remoteCmd = @"
set -euo pipefail
mkdir -p /srv/linzhuo/updates/beta /srv/linzhuo/downloads
tar -xf /var/tmp/beta-$Version.tar -C /srv/linzhuo
rm -f /var/tmp/beta-$Version.tar
ls -la /srv/linzhuo/updates/beta
"@
($remoteCmd -replace "`r`n", "`n") | & ssh $OriginHost "tr -d '\r' | bash -s"
if ($LASTEXITCODE -ne 0) { throw 'Failed to deploy beta manifests on origin' }
Write-Output "Deployed Beta v$Version to https://yl.zj-ai.cn/linzhuo/updates/beta/ (stable channel untouched)."
