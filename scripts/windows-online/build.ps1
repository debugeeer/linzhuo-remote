[CmdletBinding()]
param(
    [string]$CompilerPath,
    [string]$OutputDirectory,
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$DesktopVersion = '0.9.6',
    [ValidatePattern('^[A-Fa-f0-9]{64}$')]
    [string]$DesktopHash,
    [ValidatePattern('^[A-Fa-f0-9]{64}$')]
    [string]$DesktopX86Hash,
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Win7Version = '2026.12.10',
    [ValidatePattern('^[A-Fa-f0-9]{64}$')]
    [string]$Win7x86Hash,
    [ValidatePattern('^[A-Fa-f0-9]{64}$')]
    [string]$Win7x64Hash
)

$ErrorActionPreference = 'Stop'
if (!$DesktopHash) {
    if ($DesktopVersion -ne '0.9.6') { throw 'A new DesktopVersion requires its own -DesktopHash.' }
    $DesktopHash = 'c7abca2ed8c8ea3eb5dcb4d8584d9daccb43718ff821adc646ed4f4dee50b581'
}
if ($Win7Version -ne '2026.12.10' -and (!$Win7x86Hash -or !$Win7x64Hash)) {
    throw 'A new Win7Version requires both -Win7x86Hash and -Win7x64Hash.'
}
if (!$Win7x86Hash) { $Win7x86Hash = 'a16b31012e7d8755985b0635ff9b8099548e40530b7aab6a28126ba361166e48' }
if (!$Win7x64Hash) { $Win7x64Hash = 'ba27be44c3fe49fe5c4f0c308cb3b29fbac8cdf2fffec2b2bbdc9735817512c8' }

$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
$cache = 'dist/tools/innosetup-6.7.4/compiler/ISCC.exe'
if (!$CompilerPath) {
    $common = git -C $repo rev-parse --path-format=absolute --git-common-dir
    $candidates = @(
        (Join-Path $repo $cache)
        $(if ($common) { Join-Path (Split-Path -Parent $common) $cache })
        (Get-Command ISCC.exe -ErrorAction SilentlyContinue | Select-Object -First 1 -ExpandProperty Source)
        (Join-Path ([Environment]::GetEnvironmentVariable('ProgramFiles(x86)')) 'Inno Setup 6/ISCC.exe')
        "$env:LOCALAPPDATA/Programs/Inno Setup 6/ISCC.exe"
    )
    $CompilerPath = $candidates | Where-Object { $_ -and (Test-Path -LiteralPath $_ -PathType Leaf) } | Select-Object -First 1
}
if (!$CompilerPath) { throw 'Supply Inno Setup 6.7.4 ISCC.exe with -CompilerPath.' }
$compiler = (Resolve-Path -LiteralPath $CompilerPath).Path
$language = Join-Path (Split-Path -Parent $compiler) 'Languages/ChineseSimplified.isl'
$languageHash = '7D544B9BB1D142CFA11F2E5D3CC8ABE2E55F8E066C5124E3772675AA236E1278'
if (!(Test-Path -LiteralPath $language -PathType Leaf)) {
    $language = Join-Path $repo 'dist/tools/innosetup-6.7.4/ChineseSimplified.isl'
    if (!(Test-Path -LiteralPath $language -PathType Leaf)) {
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $language) | Out-Null
        $download = "$language.$([Guid]::NewGuid().ToString('N')).partial"
        try {
            Invoke-WebRequest -UseBasicParsing -Uri 'https://raw.githubusercontent.com/jrsoftware/issrc/is-6_7_4/Files/Languages/Unofficial/ChineseSimplified.isl' -OutFile $download -TimeoutSec 30
            if ((Get-FileHash -LiteralPath $download).Hash -ne $languageHash) { throw 'Unexpected translation checksum.' }
            try { [IO.File]::Move($download, $language) }
            catch [IO.IOException] { if (!(Test-Path -LiteralPath $language -PathType Leaf)) { throw } }
        } finally {
            [IO.File]::Delete($download)
        }
    }
}
if ((Get-FileHash -LiteralPath $language).Hash -ne $languageHash) {
    throw 'ChineseSimplified.isl does not match the Inno Setup 6.7.4 translation.'
}
if (!$OutputDirectory) { $OutputDirectory = Join-Path $repo 'dist/windows-online' }
$output = (New-Item -ItemType Directory -Force -Path $OutputDirectory).FullName
$arguments = @(
    "/O$output", "/DChineseMessages=$language", "/DDesktopVersion=$DesktopVersion", "/DDesktopHash=$DesktopHash"
    "/DWin7Version=$Win7Version", "/DWin7x86Hash=$Win7x86Hash", "/DWin7x64Hash=$Win7x64Hash"
)
if ($DesktopX86Hash) { $arguments += "/DDesktopX86Hash=$DesktopX86Hash" }
$arguments += (Join-Path $PSScriptRoot 'online.iss')
& $compiler @arguments
if ($LASTEXITCODE -ne 0) { throw "ISCC failed with exit code $LASTEXITCODE." }
Get-Item -LiteralPath (Join-Path $output "Linzhuo-$DesktopVersion-windows-online-setup.exe")
