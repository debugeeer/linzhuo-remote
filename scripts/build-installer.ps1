[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Version,
    [ValidateSet('amd64', '386')]
    [string]$Arch = 'amd64',
    [Parameter(Mandatory)]
    [string]$PackageDir,
    [string]$OutputDirectory = 'dist',
    [string]$CompilerPath = ''
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$package = (Resolve-Path -LiteralPath $PackageDir).Path
$app = Get-Item -LiteralPath (Join-Path $package 'Linzhuo.exe')
$versionInfo = $app.VersionInfo
$appVersion = "$($versionInfo.FileMajorPart).$($versionInfo.FileMinorPart).$($versionInfo.FileBuildPart)"
if ($appVersion -ne $Version) { throw "Linzhuo.exe reports $appVersion, expected $Version. Build the Windows app first." }

$toolCache = Join-Path $repo 'dist/tools/innosetup-6.7.4'
if (!$CompilerPath) {
    $candidates = @(
        (Join-Path $toolCache 'compiler/ISCC.exe'),
        (Get-Command ISCC.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1 -ExpandProperty Source),
        "${env:ProgramFiles(x86)}/Inno Setup 6/ISCC.exe",
        "$env:LOCALAPPDATA/Programs/Inno Setup 6/ISCC.exe"
    )
    $CompilerPath = $candidates | Where-Object { $_ -and (Test-Path -LiteralPath $_ -PathType Leaf) } | Select-Object -First 1
    if (!$CompilerPath) { throw 'Install Inno Setup 6.7.4 from https://jrsoftware.org/inno-setup/downloads or pass its ISCC.exe path with -CompilerPath.' }
}
$compiler = (Resolve-Path -LiteralPath $CompilerPath).Path

$language = Join-Path (Split-Path -LiteralPath $compiler) 'Languages/ChineseSimplified.isl'
if (!(Test-Path -LiteralPath $language -PathType Leaf)) {
    New-Item -ItemType Directory -Path $toolCache -Force | Out-Null
    $language = Join-Path $toolCache 'ChineseSimplified.isl'
    if (!(Test-Path -LiteralPath $language -PathType Leaf)) {
        $download = Join-Path $toolCache ('.ChineseSimplified-' + [guid]::NewGuid().ToString('N') + '.part')
        try {
            $url = 'https://raw.githubusercontent.com/jrsoftware/issrc/is-6_7_4/Files/Languages/Unofficial/ChineseSimplified.isl'
            Invoke-WebRequest -Uri $url -OutFile $download -TimeoutSec 30
            if ((Get-FileHash -LiteralPath $download -Algorithm SHA256).Hash -ne '7D544B9BB1D142CFA11F2E5D3CC8ABE2E55F8E066C5124E3772675AA236E1278') {
                throw 'The Inno Setup Chinese translation does not match the pinned release.'
            }
            Move-Item -LiteralPath $download -Destination $language -Force
        } finally {
            if (Test-Path -LiteralPath $download) { Remove-Item -LiteralPath $download }
        }
    }
}

$archLabel = if ($Arch -eq '386') { 'x86' } else { 'x64' }
$output = (New-Item -ItemType Directory -Path $OutputDirectory -Force).FullName
$innerDir = Join-Path $output ".inno-inner-$Version-$archLabel"
$script = Join-Path $PSScriptRoot 'linzhuo-setup.iss'
$bootstrapDir = Join-Path $repo 'cmd/linzhuo-setup-bootstrap'
$payloadDir = Join-Path $bootstrapDir 'payload'
$payloadFile = Join-Path $payloadDir 'setup-inner.exe'
$rsrcPrefix = Join-Path $bootstrapDir 'rsrc'
$rsrcFile = $rsrcPrefix + "_windows_$Arch.syso"
$finalExe = Join-Path $output "Linzhuo-$Version-windows-$archLabel-setup.exe"
if ((Test-Path -LiteralPath $payloadDir) -or (Test-Path -LiteralPath $rsrcFile)) {
    throw "Bootstrap build workspace is already in use. Check $bootstrapDir before retrying."
}
$savedOS, $savedArch, $savedCGO = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
New-Item -ItemType Directory -Path $innerDir | Out-Null
try {
    $appHash = (Get-FileHash -LiteralPath $app.FullName -Algorithm SHA256).Hash
    & $compiler "/O$innerDir" "/DAppVersion=$Version" "/DAppArch=$archLabel" "/DAppHash=$appHash" "/DPackageDir=$package" "/DChineseMessages=$language" $script
    if ($LASTEXITCODE -ne 0) { throw 'Building the Linzhuo Inno Setup payload failed.' }
    $innerExe = Join-Path $innerDir "Linzhuo-$Version-windows-$archLabel-setup.exe"
    New-Item -ItemType Directory -Path $payloadDir -Force | Out-Null
    Copy-Item -LiteralPath $innerExe -Destination $payloadFile -Force

    Push-Location $repo
    try {
        $env:GOOS = 'windows'
        $env:GOARCH = $Arch
        $env:CGO_ENABLED = '0'
        & go run github.com/tc-hib/go-winres@v0.3.3 simply --arch $Arch --out $rsrcPrefix --manifest gui `
            --icon 'assets/brand/linzhuo.ico' --file-version "$Version.0" --product-version "$Version.0" `
            --file-description '邻桌 Linzhuo 安装程序' --product-name 'Linzhuo' --original-filename "Linzhuo-$Version-windows-$archLabel-setup.exe"
        if ($LASTEXITCODE -ne 0) { throw 'Could not build setup bootstrapper resources.' }
        & go build -tags linzhuo_bootstrap -trimpath -ldflags '-H=windowsgui -s -w' -o $finalExe ./cmd/linzhuo-setup-bootstrap
        if ($LASTEXITCODE -ne 0) { throw "Building $archLabel setup bootstrapper failed." }
    } finally {
        Pop-Location
    }
} finally {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $savedOS, $savedArch, $savedCGO
    if (Test-Path -LiteralPath $rsrcFile) { Remove-Item -LiteralPath $rsrcFile -Force }
    if (Test-Path -LiteralPath $payloadDir) { Remove-Item -LiteralPath $payloadDir -Recurse -Force }
    if (Test-Path -LiteralPath $innerDir) { Remove-Item -LiteralPath $innerDir -Recurse -Force }
}
Get-Item -LiteralPath $finalExe
