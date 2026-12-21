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

[Languages]
Name: "zhcn"; MessagesFile: "{#ChineseMessages}"

[CustomMessages]
zhcn.LaunchLinzhuo=打开邻桌 Linzhuo
zhcn.AutoStartLinzhuo=开机自动启动邻桌（后台驻留系统托盘）
zhcn.InstallService=启用系统级远控服务（支持控制管理员弹窗、安装向导、UAC 与锁屏，推荐）
zhcn.RefreshService=同步升级已启用的无人值守服务，保留原机主和配对（需要管理员授权）

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"
Name: "autostart"; Description: "{cm:AutoStartLinzhuo}"
Name: "installservice"; Description: "{cm:InstallService}"; Check: CanOfferInstallService
Name: "refreshservice"; Description: "{cm:RefreshService}"; Check: HasAutomaticService

[Files]
Source: "{#PackageDir}\Linzhuo.exe"; DestDir: "{app}"; Flags: replacesameversion
Source: "..\LICENSE"; DestDir: "{app}\licenses"; DestName: "MIT.txt"; Flags: ignoreversion
Source: "..\assets\brand\OFL-Yongle.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion
Source: "..\THIRD-PARTY-NOTICES.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion

[Icons]
Name: "{group}\{#AppName}"; Filename: "{app}\Linzhuo.exe"; WorkingDir: "{app}"
Name: "{autodesktop}\{#AppName}"; Filename: "{app}\Linzhuo.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Registry]
Root: HKA; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Linzhuo"; ValueData: """{app}\Linzhuo.exe"" --minimized"; Flags: uninsdeletevalue; Tasks: autostart

[Run]
Filename: "{app}\Linzhuo.exe"; Description: "{cm:LaunchLinzhuo}"; Flags: postinstall nowait skipifsilent
Filename: "{app}\Linzhuo.exe"; Flags: nowait skipifnotsilent; Check: ShouldRelaunch

[Code]
const
  WM_CLOSE = $0010;

// Gracefully close a tray-resident desktop GUI instance before overwriting
// Linzhuo.exe so the post-install launch opens the new version instead of
// activating the old single-instance window. Never touches LinzhuoService.
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Wnd: HWND;
  Attempts: Integer;
begin
  Result := '';
  Wnd := FindWindowByWindowName('邻桌 Linzhuo');
  if Wnd <> 0 then
    PostMessage(Wnd, WM_CLOSE, 0, 0);
  Attempts := 0;
  while (Attempts < 40) and CheckForMutexes('Local\Linzhuo-Desktop-Instance') do
  begin
    if (Attempts = 10) or (Attempts = 20) then
    begin
      Wnd := FindWindowByWindowName('邻桌 Linzhuo');
      if Wnd <> 0 then
        PostMessage(Wnd, WM_CLOSE, 0, 0);
    end;
    Sleep(100);
    Attempts := Attempts + 1;
  end;
end;

// Silent updates use the service's own signed release channel. An interactive
// offline upgrade can update the existing service from this package as well.
function HasAutomaticService: Boolean;
var
  StartType: Cardinal;
begin
  Result := not WizardSilent and
    RegQueryDWordValue(HKLM, 'SYSTEM\CurrentControlSet\Services\LinzhuoService', 'Start', StartType) and
    (StartType = 2);
end;

function HasServiceRegistered: Boolean;
var
  StartType: Cardinal;
begin
  Result := RegQueryDWordValue(HKLM, 'SYSTEM\CurrentControlSet\Services\LinzhuoService', 'Start', StartType) and
    (StartType = 2);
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
  App, Service: String;
  WantNewService, WantRefreshService: Boolean;
begin
  if CurStep <> ssPostInstall then Exit;
  WantNewService := (not HasServiceRegistered) and ((not WizardSilent and WizardIsTaskSelected('installservice')) or HasInstallServiceArg);
  WantRefreshService := HasServiceRegistered and ((not WizardSilent and WizardIsTaskSelected('refreshservice')) or HasInstallServiceArg);
  if (not WantNewService) and (not WantRefreshService) then Exit;

  App := ExpandConstant('{app}\Linzhuo.exe');
  if CompareText(GetSHA256OfFile(App), '{#AppHash}') <> 0 then
  begin
    if not WizardSilent then
      MsgBox('桌面程序与本次安装包不一致，已跳过系统服务配置。', mbInformation, MB_OK);
    Exit;
  end;

  if WantNewService then
  begin
    if not WizardSilent then
      WizardForm.StatusLabel.Caption := '正在启用系统级远控服务（支持控制管理员弹窗与锁屏）…';
    if not ShellExec('runas', App, '--install-default-service', ExpandConstant('{app}'),
         SW_HIDE, ewWaitUntilTerminated, Code) or (Code <> 0) then
    begin
      if not WizardSilent then
        MsgBox('桌面端已安装，但未完成管理员服务授权。当前仍可使用普通远控，如需控制管理员弹窗或锁屏，可随时在「设置 → Windows 锁屏与无人值守」开启服务。', mbInformation, MB_OK);
    end;
    Exit;
  end;

  Service := ExpandConstant('{commonpf}\LinzhuoService\Linzhuo.exe');
  if not GetVersionNumbers(App, NewMS, NewLS) then Exit;
  if GetVersionNumbers(Service, OldMS, OldLS) and
     ((OldMS > NewMS) or ((OldMS = NewMS) and (OldLS >= NewLS))) then Exit;
  if not WizardSilent then
    WizardForm.StatusLabel.Caption := '正在同步升级无人值守服务…';
  if not ShellExec('runas', App, '--refresh-installed-service', ExpandConstant('{app}'),
       SW_HIDE, ewWaitUntilTerminated, Code) or (Code <> 0) then
  begin
    if not WizardSilent then
      MsgBox('桌面端已安装，无人值守服务未能同步升级。请在邻桌的无人值守设置中查看服务状态。', mbInformation, MB_OK);
  end;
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
