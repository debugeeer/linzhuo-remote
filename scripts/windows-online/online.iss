; Build with Inno Setup 6.7.4 using build.ps1.
#if (Ver >> 8) != (EncodeVer(6, 7, 4, 0) >> 8)
  #error Build this Windows 7 compatible bootstrapper with Inno Setup 6.7.4.
#endif
#define MediaBase "https://yl.zj-ai.cn/linzhuo/downloads/"

[Setup]
AppId=LinzhuoOnlineBootstrap
AppName=邻桌联网安装器
AppVersion={#DesktopVersion}
AppPublisher=Linzhuo Project
VersionInfoVersion={#DesktopVersion}.0
VersionInfoDescription=邻桌 Windows 联网安装器
OutputBaseFilename=Linzhuo-{#DesktopVersion}-windows-online-setup
SetupIconFile=..\..\assets\brand\linzhuo.ico
MinVersion=6.1sp1
PrivilegesRequired=lowest
CreateAppDir=no
Uninstallable=no
DisableProgramGroupPage=yes
DisableReadyPage=no
DisableFinishedPage=yes
CloseApplications=no
RestartApplications=no
WizardStyle=modern

[Languages]
Name: "zhcn"; MessagesFile: "{#ChineseMessages}"

[Code]
var
  ChosenName, ChosenUrl, ChosenHash, ChosenLabel, DownloadDir: String;
  DownloadPage: TDownloadWizardPage;
  ChildExitCode: Integer;

procedure SelectPackage(Major, Minor, ServicePack: Integer; const Arch: String);
begin
  if (Major = 6) and (Minor = 1) and (ServicePack >= 1) and
      ((Arch = 'x86') or (Arch = 'x64')) then begin
    ChosenLabel := 'Windows 7 SP1 ' + Arch + ' 兼容预览版 {#Win7Version}';
    ChosenName := 'Linzhuo-{#Win7Version}-win7-SP1-' + Arch + '-setup.exe';
    if Arch = 'x86' then
      ChosenHash := '{#Win7x86Hash}'
    else
      ChosenHash := '{#Win7x64Hash}';
  end else if (Major = 10) and (Minor = 0) and ((Arch = 'x64') or (Arch = 'x64compatible')) then begin
    ChosenLabel := 'Windows 10/11 x64 正式版 {#DesktopVersion}';
    ChosenName := 'Linzhuo-{#DesktopVersion}-windows-x64-setup.exe';
    ChosenHash := '{#DesktopHash}';
#ifdef DesktopX86Hash
  end else if (Major = 10) and (Minor = 0) and (Arch = 'x86') then begin
    ChosenLabel := 'Windows 10 32 位（x86）正式版 {#DesktopVersion}';
    ChosenName := 'Linzhuo-{#DesktopVersion}-windows-x86-setup.exe';
    ChosenHash := '{#DesktopX86Hash}';
#endif
  end else
    RaiseException('此系统没有对应的邻桌安装包。支持 Windows 7 SP1（32/64 位）、Windows 10 32 位和 Windows 10/11 64 位。');
  ChosenUrl := '{#MediaBase}' + ChosenName;
end;

function TakeVersionNumber(var Value: String; Separator: String): Integer;
var
  P: Integer;
begin
  P := Pos(Separator, Value);
  Result := StrToIntDef(Copy(Value, 1, P - 1), -1);
  if (P = 0) or (Result < 0) then
    RaiseException('测试平台格式为 MAJOR.MINOR.SP,ARCH，例如 6.1.1,x86。');
  Delete(Value, 1, P);
end;

function InitializeSetup: Boolean;
var
  V: TWindowsVersion;
  I, Major, Minor, SP: Integer;
  Arg, Arch, TestPlatform: String;
begin
  Result := False;
  try
    for I := 1 to ParamCount do begin
      Arg := ParamStr(I);
      if (Pos('/DOWNLOADONLY=', Uppercase(Arg)) = 1) or (Uppercase(Arg) = '/DOWNLOADONLY') then begin
        DownloadDir := Copy(Arg, Length('/DOWNLOADONLY=') + 1, Length(Arg));
        if (DownloadDir = '') or not DirExists(DownloadDir) then
          RaiseException('请用 /DOWNLOADONLY= 指定一个已存在的目录。');
        DownloadDir := ExpandFileName(DownloadDir);
      end;
      if (Pos('/TESTPLATFORM=', Uppercase(Arg)) = 1) or (Uppercase(Arg) = '/TESTPLATFORM') then begin
        TestPlatform := Lowercase(Copy(Arg, Length('/TESTPLATFORM=') + 1, Length(Arg)));
        if TestPlatform = '' then RaiseException('/TESTPLATFORM= 缺少平台参数。');
      end;
    end;
    if TestPlatform <> '' then begin
      if DownloadDir = '' then RaiseException('选包测试需要使用 /DOWNLOADONLY=，仅供下载核对。');
      Major := TakeVersionNumber(TestPlatform, '.');
      Minor := TakeVersionNumber(TestPlatform, '.');
      SP := TakeVersionNumber(TestPlatform, ',');
      SelectPackage(Major, Minor, SP, TestPlatform);
    end else begin
      GetWindowsVersionEx(V);
      if V.ProductType <> 1 then RaiseException('该安装器适用于 Windows 桌面系统。');
      if IsX86OS then Arch := 'x86'
      else if IsX64OS then Arch := 'x64'
      else if IsX64Compatible then Arch := 'x64compatible'
      else Arch := 'unsupported';
      SelectPackage(V.Major, V.Minor, V.ServicePackMajor, Arch);
    end;
    Log('Selected ' + ChosenName + ' from ' + ChosenUrl);
    Result := True;
  except
    Log(GetExceptionMessage);
    if not WizardSilent then MsgBox(GetExceptionMessage, mbError, MB_OK);
  end;
end;

procedure InitializeWizard;
begin
  DownloadPage := CreateDownloadPage('正在下载邻桌', ChosenLabel, nil);
  DownloadPage.ShowBaseNameInsteadOfUrl := True;
end;

function UpdateReadyMemo(Space, NewLine, MemoUserInfoInfo, MemoDirInfo, MemoTypeInfo,
    MemoComponentsInfo, MemoGroupInfo, MemoTasksInfo: String): String;
begin
  Result := '已选择 ' + ChosenLabel + '。' + NewLine + NewLine;
  if DownloadDir = '' then
    Result := Result + '下载并校验成功后，将打开该版本的安装程序。'
  else
    Result := Result + '下载并校验成功后，安装包将保存在 ' + DownloadDir + '。';
end;

procedure SaveDownload(const Source: String);
var
  Destination, Staged: String;
begin
  Destination := AddBackslash(DownloadDir) + ChosenName;
  if FileExists(Destination) then begin
    if CompareText(GetSHA256OfFile(Destination), ChosenHash) = 0 then Exit;
    RaiseException('目标目录已有同名文件，且 SHA-256 不符：' + Destination);
  end;
  Staged := GenerateUniqueName(DownloadDir, '.part');
  if not CopyFile(Source, Staged, True) then RaiseException('无法保存下载文件：' + Staged);
  try
    if CompareText(GetSHA256OfFile(Staged), ChosenHash) <> 0 then RaiseException('保存后的 SHA-256 校验失败。');
    if not RenameFile(Staged, Destination) then begin
      if FileExists(Destination) then
        if CompareText(GetSHA256OfFile(Destination), ChosenHash) = 0 then Exit;
      RaiseException('无法保存下载文件：' + Destination);
    end;
  finally
    DeleteFile(Staged);
  end;
end;

function NextButtonClick(CurPageID: Integer): Boolean;
begin
  Result := True;
  if CurPageID <> wpReady then Exit;
  DownloadPage.Clear;
  DownloadPage.Add(ChosenUrl, ChosenName, ChosenHash);
  DownloadPage.Show;
  try
    try
      DownloadPage.Download;
      if DownloadDir <> '' then SaveDownload(ExpandConstant('{tmp}\') + ChosenName);
    except
      Result := False;
      Log(GetExceptionMessage);
      if not DownloadPage.AbortedByUser and not WizardSilent then
        MsgBox('下载或校验失败。' + #13#10 + GetExceptionMessage + #13#10 +
          '请检查网络、系统日期和 HTTPS 证书，或从官网下载对应系统的离线安装包。', mbError, MB_OK);
    end;
  finally
    DownloadPage.Hide;
  end;
end;

function ChildArguments: String;
var
  I, P: Integer;
  Arg, Key: String;
begin
  Result := '';
  for I := 1 to ParamCount do begin
    Arg := ParamStr(I);
    Key := Uppercase(Arg);
    P := Pos('=', Key);
    if P > 0 then Delete(Key, P, Length(Key));
    { Forward only caller-facing options. SetupLdr inserts internal switches in ParamStr. }
    { VDD is a child task in the interactive x64 installer. A service
      request never opts into the driver on its own. }
    if ((Key = '/INSTALLSERVICE') and IsX64OS and
        (ChosenName = 'Linzhuo-{#DesktopVersion}-windows-x64-setup.exe')) or
       (Pos('|' + Key + '|',
        '|/SP-|/SILENT|/VERYSILENT|/SUPPRESSMSGBOXES|/NORESTART|/RESTARTEXITCODE|/NOLAUNCH|' +
        '/ALLUSERS|/CURRENTUSER|/DIR|/GROUP|/NOICONS|/TYPE|/COMPONENTS|/TASKS|/MERGETASKS|' +
        '/CLOSEAPPLICATIONS|/NOCLOSEAPPLICATIONS|/FORCECLOSEAPPLICATIONS|/RESTARTAPPLICATIONS|' +
        '/NORESTARTAPPLICATIONS|/NOCANCEL|/NOREDIRECTIONGUARD|') > 0) then begin
      { Windows path and task names cannot contain literal quotation marks. Double
        trailing backslashes so they are preserved before the closing quote. }
      if Pos('"', Arg) <> 0 then RaiseException('安装参数中含有无效引号。');
      P := Length(Arg);
      while (P > 0) and (Arg[P] = '\') do Dec(P);
      Result := Result + ' "' + Arg + Copy(Arg, P + 1, Length(Arg)) + '"';
    end;
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Source: String;
  LastError: Integer;
begin
  if (CurStep <> ssPostInstall) or (DownloadDir <> '') then Exit;
  Source := ExpandConstant('{tmp}\') + ChosenName;
  WizardForm.StatusLabel.Caption := '正在运行 ' + ChosenLabel + ' 安装程序…';
  try
    if CompareText(GetSHA256OfFile(Source), ChosenHash) <> 0 then
      RaiseException('启动前的 SHA-256 校验失败，请重新下载安装包。');
    if not Exec(Source, ChildArguments, ExpandConstant('{tmp}'), SW_SHOWNORMAL, ewWaitUntilTerminated, LastError) then
      RaiseException('无法启动安装程序：' + SysErrorMessage(LastError));
    ChildExitCode := LastError;
    Log(Format('Child setup exit code: %d', [ChildExitCode]));
  except
    ChildExitCode := 1;
    Log(GetExceptionMessage);
    if not WizardSilent then MsgBox(GetExceptionMessage, mbError, MB_OK);
  end;
end;

function GetCustomSetupExitCode: Integer;
begin
  Result := ChildExitCode;
end;
