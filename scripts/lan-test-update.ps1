[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Version,
    [string]$Notes = '局域网本地测试更新',
    [string]$Target = '',
    [switch]$IncludeSelf,
    [switch]$SkipBuild,
    [string]$KeyPath = "$env:LOCALAPPDATA\LinzhuoRelease\ed25519.pem",
    [string]$CompilerPath = 'C:\Users\王一\Documents\code\local-remote\dist\tools\innosetup-6.7.4\compiler\ISCC.exe',
    [string]$Hold = '90s'
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
if (!(Test-Path -LiteralPath $KeyPath -PathType Leaf)) {
    throw "Missing Ed25519 signing key: $KeyPath"
}

$outDir = Join-Path $repo "dist\lan-$Version"
$pkgDir = Join-Path $outDir 'pkg-x64'
$binPath = Join-Path $pkgDir 'Linzhuo.exe'
$setupPath = Join-Path $outDir "Linzhuo-$Version-windows-x64-setup.exe"

Push-Location $repo
try {
    if (!$SkipBuild -or !(Test-Path -LiteralPath $binPath) -or !(Test-Path -LiteralPath $setupPath)) {
        New-Item -ItemType Directory -Path $pkgDir -Force | Out-Null
        & .\scripts\build-windows.ps1 -Version $Version -Arch amd64 -Output $binPath
        if ($LASTEXITCODE -ne 0) { throw 'build-windows.ps1 failed' }

        & .\scripts\build-installer.ps1 -Version $Version -Arch amd64 -PackageDir $pkgDir -OutputDirectory $outDir -CompilerPath $CompilerPath
        if ($LASTEXITCODE -ne 0) { throw 'build-installer.ps1 failed' }
    }

    $serveArgs = @(
        'run', './cmd/linzhuo-release', 'serve-lan',
        '-key', $KeyPath,
        '-version', $Version,
        '-setup', $setupPath,
        '-bin', $binPath,
        '-notes', $Notes,
        '-hold', $Hold
    )
    if ($Target -ne '') {
        $serveArgs += @('-target', $Target)
    }
    if ($IncludeSelf) {
        $serveArgs += '-include-self'
    }
    & go @serveArgs
    if ($LASTEXITCODE -ne 0) { throw 'serve-lan failed' }
} finally {
    Pop-Location
}
