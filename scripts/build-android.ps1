param(
    [string]$AndroidSdk = $env:ANDROID_HOME,
    [string]$Jdk = $env:JAVA_HOME,
    [string]$Output,
    [string]$Cache = (Join-Path $env:LOCALAPPDATA 'LinzhuoAndroidBuild'),
    [switch]$InspectWebView,
    [switch]$Release,
    [ValidatePattern('^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$')]
    [string]$Version,
    [ValidateRange(1,2100000000)][int]$VersionCode
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
if ($Release -and $InspectWebView) { throw 'Release builds cannot enable WebView inspection.' }
$manifest = [xml][IO.File]::ReadAllText((Join-Path $repo 'android/AndroidManifest.xml'))
$androidNS = 'http://schemas.android.com/apk/res/android'
if (!$Version) { $Version = $manifest.DocumentElement.GetAttribute('versionName', $androidNS) }
if (!$VersionCode) { $VersionCode = [int]$manifest.DocumentElement.GetAttribute('versionCode', $androidNS) }
if (!$Output) { $Output = if ($Release) { "dist/Linzhuo-android-$Version.apk" } else { 'dist/Linzhuo-android-debug.apk' } }
$Cache = [IO.Path]::GetFullPath($Cache)
if (!$AndroidSdk) { $AndroidSdk = $env:ANDROID_SDK_ROOT }
if (!$AndroidSdk) { $AndroidSdk = Join-Path $Cache 'sdk' }
if (!$Jdk) { $Jdk = Join-Path $Cache 'jdk17' }
$AndroidSdk = [IO.Path]::GetFullPath($AndroidSdk)
$Jdk = [IO.Path]::GetFullPath($Jdk)
$sdkTools = Join-Path $AndroidSdk 'build-tools/35.0.0'
$platform = Join-Path $AndroidSdk 'platforms/android-35/android.jar'
$java = Join-Path $Jdk 'bin/java.exe'
foreach ($file in $platform,$java,(Join-Path $sdkTools 'aapt2.exe'),(Join-Path $Jdk 'bin/javac.exe')) {
    if (!(Test-Path -LiteralPath $file -PathType Leaf)) {
        throw "Missing $file. Set -AndroidSdk to an SDK with Android 35 and Build Tools 35.0.0, and -Jdk to a JDK 17 installation."
    }
}

function Run([string]$Executable, [string[]]$Arguments) {
    & $Executable @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Executable failed with exit code $LASTEXITCODE." }
}

Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem
Add-Type -AssemblyName System.Security
$tempRoot = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
$work = Join-Path $tempRoot ('linzhuo-android-' + [guid]::NewGuid())
$null = New-Item -ItemType Directory -Path $work,$Cache -Force
$outputPath = if ([IO.Path]::IsPathRooted($Output)) { [IO.Path]::GetFullPath($Output) } else { [IO.Path]::GetFullPath((Join-Path $repo $Output)) }

Push-Location -LiteralPath $work
try {
    $webRtcVersion = '144.7559.15'
    $webRtcHash = 'fc7c8d027eb33860ccbb7847988f7f942d44a92d1f575348bba6c0250cde4071'
    $dependency = Join-Path $Cache "webrtc-$webRtcVersion"
    $aar = Join-Path $dependency 'webrtc.aar'
    if (!(Test-Path -LiteralPath $aar)) {
        $null = New-Item -ItemType Directory -Path $dependency -Force
        $url = "https://repo.maven.apache.org/maven2/io/github/webrtc-sdk/android/$webRtcVersion/android-$webRtcVersion.aar"
        $download = Join-Path $work 'webrtc.aar'
        Invoke-WebRequest -Uri $url -OutFile $download -UseBasicParsing
        if ((Get-FileHash -LiteralPath $download -Algorithm SHA256).Hash -ne $webRtcHash) { throw 'WebRTC download checksum mismatch.' }
        Copy-Item -LiteralPath $download -Destination $aar
    }
    if ((Get-FileHash -LiteralPath $aar -Algorithm SHA256).Hash -ne $webRtcHash) { throw "WebRTC checksum mismatch: $aar" }
    $webRtc = Join-Path $work 'webrtc'
    [IO.Compression.ZipFile]::ExtractToDirectory($aar, $webRtc)
    $webRtcJar = Join-Path $webRtc 'classes.jar'

    $android = Join-Path $repo 'android'
    $assets = Join-Path $work 'assets'
    $brand = Join-Path $assets 'brand'
    $resources = Join-Path $work 'res'
    $drawable = Join-Path $resources 'drawable-nodpi'
    $classes = Join-Path $work 'classes'
    $dex = Join-Path $work 'dex'
    $null = New-Item -ItemType Directory -Path $brand,$drawable,$classes,$dex -Force
    Get-ChildItem -LiteralPath (Join-Path $repo 'internal/viewer/web') -File | Copy-Item -Destination $assets
    Get-ChildItem -LiteralPath (Join-Path $android 'web') -File | Copy-Item -Destination $assets -Force
    Copy-Item -LiteralPath (Join-Path $android 'licenses') -Destination $assets -Recurse
    foreach ($name in 'linzhuo-app-icon.png','Yongle-SCCommon.ttf','OFL-Yongle.txt') {
        Copy-Item -LiteralPath (Join-Path $repo "assets/brand/$name") -Destination $brand
    }
    Copy-Item -LiteralPath (Join-Path $brand 'linzhuo-app-icon.png') -Destination (Join-Path $drawable 'app_icon.png')
    $projectResources = Join-Path $android 'res'
    if (Test-Path -LiteralPath $projectResources) {
        Get-ChildItem -LiteralPath $projectResources | Copy-Item -Destination $resources -Recurse -Force
    }
    $index = Join-Path $assets 'index.html'
    $html = [IO.File]::ReadAllText($index)
    if (!$html.Contains('<head>') -or !$html.Contains('</head>')) { throw 'Viewer index has no head.' }
    foreach ($name in 'bridge.js','android.js','android.css','touchpad.js','mobile.js','mobile.css','mobile-tools.js','android-touch.js') {
        if (!(Test-Path -LiteralPath (Join-Path $assets $name))) { throw "Missing Android asset: $name" }
    }
    $tail = @'
  <link rel="stylesheet" href="/android.css">
  <script type="module" src="/android.js"></script>
</head>
'@
    $html = $html.Replace('<head>', '<head><script src="/bridge.js"></script>').Replace('</head>', $tail)
    [IO.File]::WriteAllText($index, $html, [Text.UTF8Encoding]::new($false))

    $apk = Join-Path $work 'unsigned.apk'
    $aapt = Join-Path $sdkTools 'aapt2.exe'
    # Windows aapt2 and zipalign can misinterpret absolute paths containing CJK names.
    Copy-Item -LiteralPath $platform -Destination 'android.jar'
    Copy-Item -LiteralPath (Join-Path $android 'AndroidManifest.xml') -Destination 'AndroidManifest.xml'
    Run $aapt @('compile','--dir','res','-o','resources.zip')
    $link = @('link','-I','android.jar','--manifest','AndroidManifest.xml','--replace-version','--version-name',$Version,'--version-code',[string]$VersionCode,'-o','unsigned.apk')
    if ($InspectWebView) { $link += '--debug-mode' }
    Run $aapt ($link + 'resources.zip')
    $sources = (Get-ChildItem -LiteralPath (Join-Path $android 'src') -File -Filter '*.java' -Recurse).FullName
    $bootClasses = $platform + ';' + (Join-Path $sdkTools 'core-lambda-stubs.jar')
    Run (Join-Path $Jdk 'bin/javac.exe') (@('-encoding','UTF-8','-source','8','-target','8','-bootclasspath',$bootClasses,'-classpath',$webRtcJar,'-d',$classes) + $sources)
    $program = Join-Path $work 'program.jar'
    Run (Join-Path $Jdk 'bin/jar.exe') @('cf',$program,'-C',$classes,'.')
    Run $java @('-cp',(Join-Path $sdkTools 'lib/d8.jar'),'com.android.tools.r8.D8','--min-api','29','--lib',$platform,'--output',$dex,$program,$webRtcJar)

    $zip = [IO.Compression.ZipFile]::Open($apk, [IO.Compression.ZipArchiveMode]::Update)
    try {
        # Windows aapt2 uses backslashes inside nested -A assets. Android's AssetManager
        # needs ZIP paths with forward slashes, including brand fonts and the header icon.
        foreach ($file in (Get-ChildItem -LiteralPath $assets -File -Recurse)) {
            $relative = $file.FullName.Substring($assets.Length + 1).Replace('\', '/')
            $null = [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $file.FullName, "assets/$relative")
        }
        foreach ($file in (Get-ChildItem -LiteralPath $dex -Filter '*.dex')) {
            $null = [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $file.FullName, $file.Name)
        }
        foreach ($abi in 'arm64-v8a','armeabi-v7a','x86_64','x86') {
            $name = 'libjingle_peerconnection_so.so'
            $null = [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, (Join-Path $webRtc "jni/$abi/$name"), "lib/$abi/$name", [IO.Compression.CompressionLevel]::NoCompression)
        }
    } finally {
        $zip.Dispose()
    }
    $aligned = Join-Path $work 'aligned.apk'
    $align = Join-Path $sdkTools 'zipalign.exe'
    Run $align @('-P','16','4','unsigned.apk','aligned.apk')

    $signer = Join-Path $sdkTools 'lib/apksigner.jar'
    $signed = Join-Path $work 'signed.apk'
    $keytool = Join-Path $Jdk 'bin/keytool.exe'
    if ($Release) {
        $identity = Join-Path $env:LOCALAPPDATA 'LinzhuoRelease/android'
        $key = Join-Path $identity 'release.p12'
        $passwordFile = Join-Path $identity 'pass.dpapi'
        if (!(Test-Path -LiteralPath $key) -or !(Test-Path -LiteralPath $passwordFile)) {
            throw "Restore the existing Linzhuo signing identity at $identity to build a release."
        }
        $expected = [IO.File]::ReadAllText((Join-Path $repo 'android/release-cert.sha256')).Trim()
        if ($expected -notmatch '^[0-9a-fA-F]{64}$') { throw 'Invalid pinned Android release certificate digest.' }
        $alias = 'linzhuo-android-release'
        $variable = 'LINZHUO_APK_SIGN_' + [Guid]::NewGuid().ToString('N')
        $secret = [Security.Cryptography.ProtectedData]::Unprotect([IO.File]::ReadAllBytes($passwordFile), $null, [Security.Cryptography.DataProtectionScope]::CurrentUser)
        try {
            [Environment]::SetEnvironmentVariable($variable, [Text.Encoding]::ASCII.GetString($secret), 'Process')
            $certificate = Join-Path $work 'signer.der'
            Run $keytool @('-exportcert','-keystore',$key,'-storetype','PKCS12','-storepass:env',$variable,'-alias',$alias,'-file',$certificate)
            if ((Get-FileHash -LiteralPath $certificate -Algorithm SHA256).Hash -ne $expected) {
                throw 'The keystore certificate does not match android/release-cert.sha256.'
            }
            Run $java @('-jar',$signer,'sign','--ks',$key,'--ks-key-alias',$alias,'--ks-pass',("env:" + $variable),'--v4-signing-enabled','false','--out',$signed,$aligned)
        } finally {
            [Environment]::SetEnvironmentVariable($variable, $null, 'Process')
            [Array]::Clear($secret, 0, $secret.Length)
        }
    } else {
        $key = Join-Path $Cache 'debug.keystore'
        if (!(Test-Path -LiteralPath $key)) {
            $newKey = Join-Path $work 'debug.keystore'
            Run $keytool @('-genkeypair','-keystore',$newKey,'-storepass','android','-keypass','android','-alias','androiddebugkey','-dname','CN=Android Debug,O=Linzhuo,C=CN','-keyalg','RSA','-keysize','2048','-validity','10000')
            [IO.File]::Move($newKey, $key)
        }
        Run $java @('-jar',$signer,'sign','--ks',$key,'--ks-key-alias','androiddebugkey','--ks-pass','pass:android','--v4-signing-enabled','false','--out',$signed,$aligned)
    }
    Run $java @('-jar',$signer,'verify','--verbose',$signed)
    Run $align @('-c','-P','16','4','signed.apk')
    $null = New-Item -ItemType Directory -Force ([IO.Path]::GetDirectoryName($outputPath))
    Copy-Item -LiteralPath $signed -Destination $outputPath -Force
    Get-Item -LiteralPath $outputPath
} finally {
    Pop-Location
    $resolved = (Resolve-Path -LiteralPath $work).Path
    if ([IO.Path]::GetDirectoryName($resolved) -eq $tempRoot.TrimEnd('\') -and [IO.Path]::GetFileName($resolved) -like 'linzhuo-android-*') {
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
