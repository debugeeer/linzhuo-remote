param([Parameter(Mandatory)][string] $Version)
$ErrorActionPreference = 'Stop'
$compilerDir = Join-Path $env:RUNNER_TEMP 'inno-release'
$installer = Join-Path $env:RUNNER_TEMP 'innosetup.exe'
Invoke-WebRequest 'https://github.com/jrsoftware/issrc/releases/download/is-6_7_4/innosetup-6.7.4.exe' -OutFile $installer
if ((Get-FileHash $installer).Hash -ne 'a549929319f9120716677c685535ca4671e4b937b5fdc87e2585f32d8eb30e8c') { throw 'Unexpected compiler hash' }
$p = Start-Process -WindowStyle Hidden -Wait -PassThru -FilePath $installer -ArgumentList "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /CURRENTUSER /DIR=""$compilerDir"""
if ($p.ExitCode) { throw "Inno Setup install failed $($p.ExitCode)" }
$compiler = Join-Path $compilerDir 'ISCC.exe'
$hash = @{}
foreach ($arch in 'amd64','386') {
    $label = if ($arch -eq '386') { 'x86' } else { 'x64' }
    $stem = "dist/Linzhuo-$Version-windows-$label"
    ./scripts/build-windows.ps1 -Version $Version -Arch $arch -ResumeDesktop -Output "dist/$arch/Linzhuo.exe" -PublicKey '7HzmhT46zRLVvVaLSyDqEh26YB3S+4AxDzEuhc/THR4='
    Copy-Item -LiteralPath "dist/$arch/Linzhuo.exe" -Destination "$stem.exe"
    ./scripts/build-installer.ps1 -Version $Version -Arch $arch -PackageDir "dist/$arch" -CompilerPath $compiler
    $hash[$arch] = (Get-FileHash "$stem-setup.exe").Hash
}
./scripts/windows-online/build.ps1 -CompilerPath $compiler -OutputDirectory dist -DesktopVersion $Version -DesktopHash $hash.amd64 -DesktopX86Hash $hash['386']
