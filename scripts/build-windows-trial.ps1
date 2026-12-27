# Local-only: no signing, upload, manifest changes, installation or LAN commands.
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Version,
    [Parameter(Mandatory)][string]$OutputDirectory,
    [Parameter(Mandatory)][string]$PublicKey,
    [string]$CompilerPath = '',
    [ValidateSet('amd64','386')][string]$Arch = 'amd64'
)

$ErrorActionPreference = 'Stop'
$out = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputDirectory)
if (Test-Path -LiteralPath $out) { throw "Choose a new trial directory: $out" }
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
Push-Location $repo
try {
    $revision = git rev-parse HEAD
    if ($LASTEXITCODE -ne 0) { throw 'This check requires a Git checkout.' }
    $dirty = git status --porcelain
    if ($LASTEXITCODE -ne 0 -or $dirty) { throw 'Use a clean checkout so the trial is reproducible.' }

    & go test -p 2 -count=1 ./...
    if ($LASTEXITCODE) { throw 'Go tests failed.' }
    & go vet -p 2 ./...
    if ($LASTEXITCODE) { throw 'Go vet failed.' }
    & node --test internal/viewer/connection-status.test.mjs internal/viewer/recovery.test.mjs internal/viewer/clipboard-chunks.test.mjs
    if ($LASTEXITCODE) { throw 'Viewer protocol tests failed.' }
    & python -B -m unittest -v internal.viewer.tests.test_clipboard_files internal.viewer.tests.test_key_release internal.viewer.tests.test_background
    if ($LASTEXITCODE) { throw 'Headless Playwright tests failed.' }

    $appDir = Join-Path $out 'app'
    $binary = Join-Path $appDir 'Linzhuo.exe'
    & "$PSScriptRoot/build-windows.ps1" -Version $Version -Arch $Arch -Output $binary -BuildKind trial -ResumeDesktop -PublicKey $PublicKey
    $exe = Get-Item -LiteralPath $binary
    $id = "trial-" + (git rev-parse --short=12 HEAD) + "-resume"
    if (!$exe.VersionInfo.FileDescription.Contains("[$id]")) { throw 'Trial revision mismatch.' }
    $exeHash = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash

    & "$PSScriptRoot/build-installer.ps1" -Version $Version -Arch $Arch -PackageDir $appDir -OutputDirectory $out -CompilerPath $CompilerPath
    $label = if ($Arch -eq 'amd64') { 'x64' } else { 'x86' }
    $setup = Get-Item -LiteralPath (Join-Path $out "Linzhuo-$Version-windows-$label-setup.exe")
    if ($setup.VersionInfo.FileVersion -ne "$Version.0" -or $setup.VersionInfo.ProductVersion -ne "$Version.0" -or
        (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash -ne $exeHash -or (git rev-parse HEAD) -ne $revision) {
        throw 'Trial package changed or has inconsistent version information.'
    }
    # The desktop and unattended service are modes of the same executable.
    [ordered]@{
        buildId = $id; revision = $revision; architecture = $Arch
        desktopVersion = $Version; serviceVersion = $Version
        binary = 'app/Linzhuo.exe'; binarySHA256 = $exeHash
        installer = $setup.Name; installerSHA256 = (Get-FileHash -LiteralPath $setup.FullName -Algorithm SHA256).Hash
    } | ConvertTo-Json | Set-Content -Encoding ascii -LiteralPath (Join-Path $out 'trial-info.json')
} finally {
    Pop-Location
}
