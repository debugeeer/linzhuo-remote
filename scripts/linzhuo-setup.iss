#define AppName "邻桌 Linzhuo"
#ifndef AppArch
  #define AppArch "x64"
#endif

[Setup]
AppId={{D829ABAA-9505-4431-ADBD-4009C03DC4BF}
AppName={#AppName}
AppVersion={#AppVersion}
AppPublisher=Linzhuo Project
AppPublisherURL=https://lz.zj-ai.cn/
AppSupportURL=https://github.com/manibookmark/linzhuo-remote/issues
AppUpdatesURL=https://lz.zj-ai.cn/
DefaultDirName={autopf}\Linzhuo
DefaultGroupName={#AppName}
DisableDirPage=yes
DisableProgramGroupPage=yes
AllowNoIcons=yes
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=commandline
#if AppArch == "x86"
ArchitecturesAllowed=x86compatible
#else
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
#endif
MinVersion=10.0
CloseApplications=yes
CloseApplicationsFilter=*.exe
RestartApplications=yes
OutputDir=..\dist
OutputBaseFilename=Linzhuo-{#AppVersion}-windows-{#AppArch}-setup
SetupIconFile=..\assets\brand\linzhuo.ico
UninstallDisplayIcon={app}\Linzhuo.exe
VersionInfoDescription={#AppName} 安装程序
VersionInfoProductName=Linzhuo
VersionInfoVersion={#AppVersion}.0
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
DisableWelcomePage=no
ShowLanguageDialog=no
LanguageDetectionMethod=uilanguage

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"
Name: "zhcn"; MessagesFile: "{#ChineseMessages}"

[CustomMessages]
english.LaunchLinzhuo=Launch Linzhuo
english.AutoStartLinzhuo=Start Linzhuo automatically at sign-in (minimized to system tray)
english.InstallService=Enable unattended system service (supports UAC prompts, admin dialogs, and lock screen; recommended)
english.RefreshService=Upgrade existing unattended service while keeping owner pairing (requires administrator approval)
english.InstallVDD=Headless display support (downloads, verifies, and installs Parsec Virtual Display Driver; auto-recovery confirmed separately)
english.HeadlessRecoveryShortcut=Linzhuo Headless Auto-Recovery Settings
english.HashMismatchMsg=The installed desktop binary does not match this installer. Skipping system service configuration.
english.ServiceInstallStatus=Enabling system remote control service (supports UAC prompts and lock screen)...
english.ServiceInstallFailMsg=Linzhuo is installed, but administrator service setup was not completed. Standard remote control still works; you can enable the service anytime under Settings -> Host.
english.ServiceRefreshStatus=Upgrading unattended system service...
english.ServiceRefreshFailMsg=Linzhuo is installed, but the unattended service could not be upgraded. Check service status in Linzhuo Host settings.
english.VddKeepFailMsg=Virtual display setup did not complete; the existing unattended service was left unchanged.
english.ServiceVddStatus=Configuring unattended service and headless display support (existing virtual display driver will be kept)...
english.NvidiaDriverWarnMsg=Virtual display driver detected. NVIDIA driver 616.56 may prevent virtual display activation after reboot and lower framerate; NVIDIA fixed this in 616.86. No driver reinstall is needed.
english.VddUnavailableMsg=The unattended service was preserved, but the virtual display driver is not yet ready. Check network and service status under Settings -> Host.
zhcn.LaunchLinzhuo=打开邻桌 Linzhuo
zhcn.AutoStartLinzhuo=开机自动启动邻桌（后台驻留系统托盘）
zhcn.InstallService=启用系统级远控服务（支持控制管理员弹窗、安装向导、UAC 与锁屏，推荐）
zhcn.RefreshService=同步升级已启用的无人值守服务，保留原机主和配对（需要管理员授权）
zhcn.InstallVDD=无屏支持（联网下载、校验并安装 Parsec 虚拟显示驱动，无需 Parsec 应用。自动恢复另行确认）
zhcn.HeadlessRecoveryShortcut=邻桌无屏自动恢复设置
zhcn.HashMismatchMsg=桌面程序与本次安装包不一致，已跳过系统服务配置。
zhcn.ServiceInstallStatus=正在启用系统级远控服务（支持控制管理员弹窗与锁屏）…
zhcn.ServiceInstallFailMsg=桌面端已安装，但未完成管理员服务授权。当前仍可使用普通远控，如需控制管理员弹窗或锁屏，可随时在「设置 → 被控」开启服务。
zhcn.ServiceRefreshStatus=正在同步升级无人值守服务…
zhcn.ServiceRefreshFailMsg=桌面端已安装，无人值守服务未能同步升级。请在邻桌的无人值守设置中查看服务状态。
zhcn.VddKeepFailMsg=未完成虚拟屏配置，已有无人值守服务保持不变。
zhcn.ServiceVddStatus=正在配置无人值守与无屏支持，已有虚拟显示驱动将保留…
zhcn.NvidiaDriverWarnMsg=已检测到虚拟显示驱动。当前 NVIDIA 616.56 可能导致重启后虚拟屏无法启用、远控帧率降低。NVIDIA 在 616.86 中修复了这个问题。无需重装虚拟屏驱动。
zhcn.VddUnavailableMsg=无人值守服务已保留，但虚拟显示驱动尚不可用。请检查网络和服务运行状态，在「设置 → 被控」查看虚拟屏状态或重试安装。

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"
Name: "autostart"; Description: "{cm:AutoStartLinzhuo}"
Name: "installservice"; Description: "{cm:InstallService}"; Check: CanOfferInstallService; Flags: checkablealone
#if AppArch == "x64"
Name: "installservice\vdd"; Description: "{cm:InstallVDD}"; Check: IsX64OS and CanOfferInstallService; Flags: unchecked checkedonce dontinheritcheck
#endif
Name: "refreshservice"; Description: "{cm:RefreshService}"; Check: HasAutomaticService; Flags: checkablealone
#if AppArch == "x64"
Name: "refreshservice\vdd"; Description: "{cm:InstallVDD}"; Check: IsX64OS and HasAutomaticService; Flags: unchecked checkedonce dontinheritcheck
#endif

[Files]
Source: "{#PackageDir}\Linzhuo.exe"; DestDir: "{app}"; Flags: replacesameversion
Source: "..\LICENSE"; DestDir: "{app}\licenses"; DestName: "MIT.txt"; Flags: ignoreversion
Source: "..\assets\brand\OFL-Yongle.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion
Source: "..\THIRD-PARTY-NOTICES.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion

[Icons]
Name: "{group}\{#AppName}"; Filename: "{app}\Linzhuo.exe"; WorkingDir: "{app}"
#if AppArch == "x64"
Name: "{group}\{cm:HeadlessRecoveryShortcut}"; Filename: "{app}\Linzhuo.exe"; Parameters: "--headless-recovery-settings"; WorkingDir: "{app}"; Check: IsX64OS
#endif
Name: "{autodesktop}\{#AppName}"; Filename: "{app}\Linzhuo.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Registry]
Root: HKA; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Linzhuo"; ValueData: """{app}\Linzhuo.exe"" --minimized"; Flags: uninsdeletevalue; Tasks: autostart

[Run]
Filename: "{app}\Linzhuo.exe"; Description: "{cm:LaunchLinzhuo}"; Flags: postinstall nowait skipifsilent
Filename: "{app}\Linzhuo.exe"; Flags: nowait skipifnotsilent; Check: ShouldRelaunch

[Code]
// The updater owns session persistence and exit. Never close a window based
// on a non-unique title. Give it time to release the single-instance mutex.
// Inno's Restart Manager handles actual file owners during manual upgrades.
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Attempts: Integer;
begin
  Result := '';
  if not WizardSilent then Exit;
  Attempts := 0;
  while (Attempts < 100) and CheckForMutexes('Local\Linzhuo-Desktop-Instance') do
  begin
    Sleep(100);
    Attempts := Attempts + 1;
  end;
end;

// Silent updates use the service's own signed release channel. An interactive
// offline upgrade can update the existing service from this package as well.
function ServiceStartsAutomatically: Boolean;
var
  StartType: Cardinal;
begin
  Result := RegQueryDWordValue(HKLM, 'SYSTEM\CurrentControlSet\Services\LinzhuoService', 'Start', StartType) and
    (StartType = 2);
end;

function HasAutomaticService: Boolean;
begin
  Result := not WizardSilent and ServiceStartsAutomatically;
end;

function HasServiceRegistered: Boolean;
begin
  { A manual or disabled service is not a fresh installation. }
  Result := RegKeyExists(HKLM, 'SYSTEM\CurrentControlSet\Services\LinzhuoService');
end;

function CanOfferInstallService: Boolean;
begin
  Result := not WizardSilent and not HasServiceRegistered;
end;

function HasInstallServiceArg: Boolean;
var
  I: Integer;
begin
  Result := False;
  for I := 1 to ParamCount do
    if CompareText(ParamStr(I), '/INSTALLSERVICE') = 0 then
      Result := True;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Code: Integer;
  OldMS, OldLS, NewMS, NewLS: Cardinal;
  App, Service, Action, Failure: String;
  WantNewService, WantRefreshService, WantVDD: Boolean;
begin
  if CurStep <> ssPostInstall then Exit;
  WantNewService := (not HasServiceRegistered) and ((not WizardSilent and WizardIsTaskSelected('installservice')) or HasInstallServiceArg);
  WantRefreshService := ServiceStartsAutomatically and ((not WizardSilent and WizardIsTaskSelected('refreshservice')) or HasInstallServiceArg);
  if (not WantNewService) and (not WantRefreshService) then Exit;
  WantVDD := False;
#if AppArch == "x64"
  { /INSTALLSERVICE alone and silent updates never opt in to a driver. }
  WantVDD := not WizardSilent and IsX64OS and
    ((WantNewService and WizardIsTaskSelected('installservice') and WizardIsTaskSelected('installservice\vdd')) or
     (WantRefreshService and WizardIsTaskSelected('refreshservice') and WizardIsTaskSelected('refreshservice\vdd')));
#endif

  App := ExpandConstant('{app}\Linzhuo.exe');
  if CompareText(GetSHA256OfFile(App), '{#AppHash}') <> 0 then
  begin
    if not WizardSilent then
      MsgBox(CustomMessage('HashMismatchMsg'), mbInformation, MB_OK);
    Exit;
  end;

  if WantNewService then
  begin
    Action := '--install-default-service';
    Failure := CustomMessage('ServiceInstallFailMsg');
    if not WizardSilent then
      WizardForm.StatusLabel.Caption := CustomMessage('ServiceInstallStatus');
  end else begin
    Service := ExpandConstant('{commonpf}\LinzhuoService\Linzhuo.exe');
    if not GetVersionNumbers(App, NewMS, NewLS) then Exit;
    Action := '--refresh-installed-service';
    Failure := CustomMessage('ServiceRefreshFailMsg');
    if GetVersionNumbers(Service, OldMS, OldLS) and
       ((OldMS > NewMS) or ((OldMS = NewMS) and (OldLS >= NewLS))) then
    begin
      if not WantVDD then Exit;
      Action := '--keep-installed-service';
      Failure := CustomMessage('VddKeepFailMsg');
    end;
    if not WizardSilent then
      WizardForm.StatusLabel.Caption := CustomMessage('ServiceRefreshStatus');
  end;
  if WantVDD then
  begin
    Action := '--with-vdd ' + Action;
    WizardForm.StatusLabel.Caption := CustomMessage('ServiceVddStatus');
  end;
  if ShellExec('runas', App, Action, ExpandConstant('{app}'), SW_HIDE, ewWaitUntilTerminated, Code) then
  begin
    if Code = 0 then Exit;
    if WantVDD and (Code = 3) then
    begin
      MsgBox(CustomMessage('NvidiaDriverWarnMsg'), mbInformation, MB_OK);
      Exit;
    end;
    if WantVDD and (Code = 2) then
      Failure := CustomMessage('VddUnavailableMsg');
  end;
  if not WizardSilent then MsgBox(Failure, mbInformation, MB_OK);
end;

// Silent updates relaunch the app; /NOLAUNCH lets scripted installs skip it.
function ShouldRelaunch: Boolean;
var
  I: Integer;
begin
  Result := True;
  for I := 1 to ParamCount do
    if CompareText(ParamStr(I), '/NOLAUNCH') = 0 then
      Result := False;
end;
