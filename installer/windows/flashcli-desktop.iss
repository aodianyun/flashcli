; flashcli-desktop Windows UI installer (Inno Setup 6.6+).
;
; Build on Windows after scripts/build_go.sh has produced dist/go:
;   powershell -ExecutionPolicy Bypass -File scripts/build_windows_installer.ps1
;
; The installer is a thin UI wrapper around flashserver-setup.exe. It bundles
; the Linux payload so the WSL install does not need a second network fetch.

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#ifndef PayloadDir
  #define PayloadDir "..\..\dist\go"
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist\windows"
#endif
#ifndef ProductName
  #ifdef ServerOnly
    #define ProductName "flashcli-server"
  #else
    #define ProductName "flashcli-desktop"
  #endif
#endif

[Setup]
#ifdef ServerOnly
AppId={{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E22}
AppName=flashcli-server
DefaultDirName={autopf}\flashcli-server
DefaultGroupName=flashcli-server
OutputBaseFilename=flashcli-server-setup-windows-wsl-amd64
UninstallDisplayIcon={app}\payload\flashserver-setup.exe
#else
AppId={{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E21}
AppName=flashcli-desktop
DefaultDirName={autopf}\flashcli-desktop
DefaultGroupName=flashcli-desktop
OutputBaseFilename=flashcli-desktop-setup-windows-wsl-amd64
UninstallDisplayIcon={app}\flashcli-desktop.exe
#endif
AppVersion={#AppVersion}
SetupIconFile=flashcli-desktop.ico
AppPublisher=FlashHub
AppPublisherURL=https://flashhub.top
DisableProgramGroupPage=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64
ArchitecturesInstallIn64BitMode=x64
OutputDir={#OutputDir}
Compression=lzma
SolidCompression=yes
WizardStyle=modern
SetupLogging=yes
UsePreviousAppDir=yes
CloseApplications=yes
RestartApplications=no

[Files]
Source: "{#PayloadDir}\flashserver-setup-windows-amd64.exe"; DestDir: "{tmp}"; DestName: "flashserver-setup-windows-amd64.exe"; Flags: dontcopy
Source: "{#PayloadDir}\flashserver-setup-windows-amd64.exe"; DestDir: "{app}\payload"; DestName: "flashserver-setup.exe"; Flags: ignoreversion
Source: "{#PayloadDir}\flashserver-agent-windows-amd64.exe"; DestDir: "{app}\payload"; DestName: "flashserver-agent.exe"; Flags: ignoreversion
#ifndef ServerOnly
Source: "{#PayloadDir}\flashcli-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
#endif
Source: "{#PayloadDir}\flashcli_bundle-*.whl"; DestDir: "{app}\payload"; Flags: ignoreversion
; x64-only installer: WSL2 is amd64 here, so the arm64 pair is not shipped.
Source: "{#PayloadDir}\flashcli-linux-amd64"; DestDir: "{app}\payload"; Flags: ignoreversion
Source: "{#PayloadDir}\flashserver-linux-amd64"; DestDir: "{app}\payload"; Flags: ignoreversion
Source: "{#PayloadDir}\sha256sums.txt"; DestDir: "{app}\payload"; Flags: ignoreversion

#ifndef ServerOnly
[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut to the flashcli desktop client"; GroupDescription: "Additional icons:"

[Icons]
Name: "{autoprograms}\flashcli desktop"; Filename: "{app}\flashcli-desktop.exe"
Name: "{autodesktop}\flashcli desktop"; Filename: "{app}\flashcli-desktop.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\flashcli-desktop.exe"; Description: "Launch flashcli desktop"; Flags: postinstall nowait skipifsilent; Check: SetupReady
#endif

[Code]
const
  CrLf = #13#10;

var
  OtherUninstaller: String;
  OtherInstallDir: String;
  OtherPurgeData: Boolean;
  OtherFlavorPresent: Boolean;
  ConflictPage, DataPage: TInputOptionWizardPage;

// The UI and headless variants share the same WSL runtime/state and must not
// be installed side by side. Block the second variant explicitly instead of
// letting two uninstallers and two autostart tasks fight over one runtime.
function OtherProductInstalled: Boolean;
var
  Key: String;
begin
#ifdef ServerOnly
  Key := 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E21}_is1';
#else
  Key := 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E22}_is1';
#endif
  Result := RegKeyExists(HKLM, Key) or RegKeyExists(HKCU, Key);
end;

function RegValue(const Key: String; const Name: String): String;
begin
  Result := '';
  if RegQueryStringValue(HKCU, Key, Name, Result) then
    Exit;
  if RegQueryStringValue(HKLM, Key, Name, Result) then
    Exit;
  Result := '';
end;

function TrimTrailingBackslash(const Value: String): String;
var
  I: Integer;
begin
  I := Length(Value);
  while (I > 3) and (Value[I] = '\') do
    Dec(I);
  Result := Copy(Value, 1, I);
end;

// A native Windows installation shares the desktop/server app names with this
// WSL package but uses different AppIds. Detect it so the two flavors never
// coexist; the user may uninstall it (optionally with its data) from here.
function FindNativeFlavor: Boolean;
var
  Keys: array[0..1] of String;
  I: Integer;
  InstallLocation, UninstallString: String;
begin
  Result := False;
  OtherUninstaller := '';
  OtherInstallDir := '';
  Keys[0] := 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E23}_is1';
  Keys[1] := 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E24}_is1';
  for I := 0 to 1 do
  begin
    InstallLocation := RegValue(Keys[I], 'InstallLocation');
    UninstallString := RegValue(Keys[I], 'UninstallString');
    if UninstallString <> '' then
    begin
      OtherUninstaller := RemoveQuotes(UninstallString);
      OtherInstallDir := TrimTrailingBackslash(InstallLocation);
      Result := True;
      Exit;
    end;
  end;
end;

function OtherNativeFlavorInstalled: Boolean;
begin
  Result :=
    RegKeyExists(HKCU, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E23}_is1') or
    RegKeyExists(HKCU, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E24}_is1') or
    RegKeyExists(HKLM, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E23}_is1') or
    RegKeyExists(HKLM, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E24}_is1');
end;

function InitializeSetup: Boolean;
begin
  Result := True;
  if OtherProductInstalled then
  begin
    MsgBox('flashcli-desktop and flashcli-server are mutually exclusive.' + CrLf +
      CrLf + 'Uninstall the other variant before installing this one.', mbError, MB_OK);
    Result := False;
    Exit;
  end;
  OtherUninstaller := '';
  OtherInstallDir := '';
  OtherPurgeData := False;
  OtherFlavorPresent := FindNativeFlavor;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := '';
  NeedsRestart := False;
  if OtherFlavorPresent then
    OtherPurgeData := (ConflictPage.SelectedValueIndex = 0) and
      (DataPage.SelectedValueIndex = 0)
  else
    OtherPurgeData := False;
  if not OtherFlavorPresent then
    Exit;
  if (OtherUninstaller = '') or not FileExists(OtherUninstaller) then
    Result := 'The previous native Windows installation uninstaller could not be found. Uninstall it manually and retry.';
end;
function SetupGetCurrentProcessId: Cardinal;
external 'GetCurrentProcessId@kernel32.dll stdcall';

var
  PurgeModels: Boolean;
  RemoveCLI: Boolean;
  PurgeSettings: Boolean;
  PurgeDistro: Boolean;
  SetupOK: Boolean;
  SetupReboot: Boolean;
  SetupError: String;
  ProgressPage: TOutputProgressWizardPage;
  ProgressCancelButton: TNewButton;
  ProgressCancelled: Boolean;
  SetupRunning: Boolean;
  CancelWaitStarted: Boolean;
  CancelRequestSent: Boolean;
  CancelPath: String;
  WSLDirPage: TInputDirWizardPage;
  WSLShutdownConsent: TNewCheckBox;
  UninstallForm: TSetupForm;
  CbAll, CbModels, CbCli, CbSettings, CbDistro: TCheckBox;

// The setup engine keeps Windows-side state (client settings, the distro
// marker and the setup log) under %LOCALAPPDATA%\flashcli-desktop. Older
// releases used "FlashServer"; the engine migrates it on first use, so reads
// fall back to the legacy path.
function StateDir: String;
begin
  Result := ExpandConstant('{localappdata}') + '\flashcli-desktop';
end;

function ReadStateFile(const Name: String; var A: AnsiString): Boolean;
begin
  Result := LoadStringFromFile(StateDir + '\' + Name, A);
  if not Result then
    Result := LoadStringFromFile(ExpandConstant('{localappdata}') + '\FlashServer\' + Name, A);
end;

// Extra arguments for `flashserver-setup --uninstall`, decided by the
// checkboxes shown before the uninstall starts.
function GetPurgeArgs(Param: String): String;
begin
  Result := '';
  if PurgeModels then
    Result := Result + ' --purge-models';
  if RemoveCLI then
    Result := Result + ' --remove-cli';
  if PurgeSettings then
    Result := Result + ' --purge-settings';
  if PurgeDistro then
    Result := Result + ' --purge-distro';
end;

// Test-only override: tests/release/windows_package.ps1 sets
// FLASHCLI_SETUP_DISTRO so install-smoke configures a disposable WSL distro
// instead of the user's flashserver_ubuntu runtime. Production leaves it unset.
function CustomDistroArg(Param: String): String;
var
  Distro: String;
begin
  Distro := Trim(GetEnv('FLASHCLI_SETUP_DISTRO'));
  if Distro <> '' then
    Result := ' --distro "' + Distro + '"'
  else
    Result := '';
end;

// Test-only: keep the disposable distro disk off the system drive.
function DefaultWSLDir: String; forward;

function CustomWSLDirArg(Param: String): String;
var
  WSLDir: String;
begin
  WSLDir := Trim(GetEnv('FLASHCLI_SETUP_WSL_DIR'));
  if WSLDir <> '' then
    Result := ' --wsl-dir "' + WSLDir + '"'
  else
    Result := '';
end;

// Test-only: reuse a local Ubuntu rootfs instead of downloading it again.
function CustomDistroRootfsArg(Param: String): String;
var
  Rootfs: String;
begin
  Result := '';
  if Trim(GetEnv('FLASHCLI_SETUP_DISTRO')) = '' then
    Exit;
  Rootfs := Trim(GetEnv('FLASHCLI_SETUP_DISTRO_ROOTFS'));
  if Rootfs <> '' then
    Result := ' --distro-rootfs "' + Rootfs + '"';
end;

procedure RequestSetupCancel;
begin
  if ProgressCancelled then
    Exit;
  CancelWaitStarted := True;
  CancelRequestSent := False;
  if not SaveStringToFile(CancelPath, 'cancel', False) then
  begin
    MsgBox('Could not send the cancellation request. Setup must remain open while the WSL operation finishes.' + #13#10 +
      'Log: ' + StateDir + '\logs\setup.log', mbError, MB_OK);
    Exit;
  end;
  ProgressCancelled := True;
  CancelRequestSent := True;
  ProgressCancelButton.Enabled := False;
  ProgressPage.Msg1Label.Caption := 'Cancellation requested.' + #13#10#13#10 +
    'Waiting for the setup engine to stop safely and record any active Store operation. The log remains available.';
end;

procedure ProgressCancelClick(Sender: TObject);
begin
  RequestSetupCancel;
end;

procedure CancelButtonClick(CurPageID: Integer; var Cancel, Confirm: Boolean);
begin
  if SetupRunning then
  begin
    RequestSetupCancel;
    Cancel := False;
    Confirm := False;
  end;
end;

{ Keep the progress bar and Cancel button on the bottom row, right-aligned. }
procedure LayoutProgressPage;
begin
  ProgressPage.ProgressBar.Top :=
    ProgressPage.Msg1Label.Parent.Height - ProgressPage.ProgressBar.Height - ScaleY(16);
  ProgressPage.ProgressBar.Width :=
    ProgressPage.Msg1Label.Width - ProgressCancelButton.Width - ScaleX(24);
  ProgressCancelButton.Left :=
    ProgressPage.ProgressBar.Left + ProgressPage.ProgressBar.Width + ScaleX(12);
  ProgressCancelButton.Top := ProgressPage.ProgressBar.Top +
    (ProgressPage.ProgressBar.Height - ProgressCancelButton.Height) div 2;
end;

// Removing the distro already removes the model cache and the CLI inside it,
// so those options are forced on and disabled.
procedure SyncDistroDependent;
begin
  CbModels.Enabled := not CbDistro.Checked;
  CbCli.Enabled := not CbDistro.Checked;
  if CbDistro.Checked then
  begin
    CbModels.Checked := True;
    CbCli.Checked := True;
  end;
end;

procedure DistroOptionClick(Sender: TObject);
begin
  SyncDistroDependent;
end;

procedure SelectAllClick(Sender: TObject);
begin
  CbModels.Checked := CbAll.Checked;
  CbCli.Checked := CbAll.Checked;
  CbSettings.Checked := CbAll.Checked;
  CbDistro.Checked := CbAll.Checked;
  SyncDistroDependent;
end;

// The Inno uninstaller has no wizard pages, so show a small custom form with
// the optional cleanup choices. Defaults keep all data.
procedure ShowUninstallOptions;
var
  Title: TNewStaticText;
  Btn: TButton;
begin
  UninstallForm := CreateCustomForm(540, 304, False, False);
  try
    UninstallForm.Caption := 'flashcli-desktop 卸载选项';
    UninstallForm.Position := poScreenCenter;
    UninstallForm.BorderStyle := bsDialog;

    Title := TNewStaticText.Create(UninstallForm);
    Title.Parent := UninstallForm;
    Title.Left := ScaleX(16);
    Title.Top := ScaleY(14);
    Title.Width := ScaleX(508);
    Title.Caption := '默认保留模型缓存和设置。勾选以下项目会在卸载时一并删除：';

    CbAll := TCheckBox.Create(UninstallForm);
    CbAll.Parent := UninstallForm;
    CbAll.Left := ScaleX(16);
    CbAll.Top := ScaleY(46);
    CbAll.Width := ScaleX(508);
    CbAll.Caption := '全选可清理项目（保留 WSL 恢复记录）';
    CbAll.Checked := False;
    CbAll.OnClick := @SelectAllClick;

    CbModels := TCheckBox.Create(UninstallForm);
    CbModels.Parent := UninstallForm;
    CbModels.Left := ScaleX(16);
    CbModels.Top := ScaleY(80);
    CbModels.Width := ScaleX(508);
    CbModels.Caption := '模型缓存、权重和运行环境（~/.flashcli，不可恢复）';
    CbModels.Checked := False;

    CbCli := TCheckBox.Create(UninstallForm);
    CbCli.Parent := UninstallForm;
    CbCli.Left := ScaleX(16);
    CbCli.Top := ScaleY(114);
    CbCli.Width := ScaleX(508);
    CbCli.Caption := 'flashcli 命令行（/usr/local/bin/flashcli）';
    CbCli.Checked := False;

    CbSettings := TCheckBox.Create(UninstallForm);
    CbSettings.Parent := UninstallForm;
    CbSettings.Left := ScaleX(16);
    CbSettings.Top := ScaleY(148);
    CbSettings.Width := ScaleX(508);
    CbSettings.Caption := '客户端 API URL（保留 WSL 所有权、恢复记录与日志）';
    CbSettings.Checked := False;

    CbDistro := TCheckBox.Create(UninstallForm);
    CbDistro.Parent := UninstallForm;
    CbDistro.Left := ScaleX(16);
    CbDistro.Top := ScaleY(182);
    CbDistro.Width := ScaleX(508);
    CbDistro.Caption := '删除 Ubuntu 发行版及虚拟磁盘（释放 VHDX 空间，Ubuntu 内所有数据丢失）';
    CbDistro.Checked := False;
    CbDistro.OnClick := @DistroOptionClick;
    SyncDistroDependent;

    Btn := TButton.Create(UninstallForm);
    Btn.Parent := UninstallForm;
    Btn.Caption := '继续卸载';
    Btn.ModalResult := mrOk;
    Btn.Default := True;
    Btn.Left := ScaleX(408);
    Btn.Top := ScaleY(254);
    Btn.Width := ScaleX(116);
    Btn.Height := ScaleY(30);

    UninstallForm.ShowModal;
    PurgeModels := CbModels.Checked;
    RemoveCLI := CbCli.Checked;
    PurgeSettings := CbSettings.Checked;
    PurgeDistro := CbDistro.Checked;
  finally
    UninstallForm.Free;
  end;
end;

function InitializeUninstall: Boolean;
begin
  Result := True;
  if UninstallSilent() then
    Exit;
  ShowUninstallOptions;
end;

// [UninstallRun] constants are expanded at install time, so the setup engine
// (and its dynamic cleanup flags) must be started here, at uninstall time.
procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  ResultCode: Integer;
  Args: String;
begin
  if CurUninstallStep = usUninstall then
  begin
#ifndef ServerOnly
    Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM flashcli-desktop.exe', '',
      SW_HIDE, ewWaitUntilTerminated, ResultCode);
#endif
    Args := '--uninstall --backend wsl' + GetPurgeArgs('') + CustomDistroArg('');
    if not Exec(ExpandConstant('{app}\payload\flashserver-setup.exe'), Args,
        ExpandConstant('{app}'), SW_HIDE, ewWaitUntilTerminated, ResultCode) then
      MsgBox('Could not start flashserver-setup.exe.', mbError, MB_OK)
    else if ResultCode <> 0 then
      MsgBox('flashserver-setup --uninstall exited with code ' +
        IntToStr(ResultCode) + '.' + #13#10#13#10 +
        'See ' + StateDir + '\logs\setup.log.', mbError, MB_OK);
  end;
end;

function SetupReady: Boolean;
begin
  Result := SetupOK;
end;

function TrimRight(const S: String): String;
var
  I: Integer;
begin
  I := Length(S);
  while (I > 0) and ((S[I] = ' ') or (S[I] = #9) or (S[I] = #13) or (S[I] = #10)) do
    Dec(I);
  Result := Copy(S, 1, I);
end;

{ Keeps only printable ASCII. Windows tools such as wsl.exe emit UTF-16LE,
  which would otherwise show up as spaced-out garbage in the log view. }
function CleanProgressLine(const Value: String): String;
var
  I: Integer;
  C: Char;
begin
  Result := '';
  for I := 1 to Length(Value) do
  begin
    C := Value[I];
    if (C >= ' ') and (C <= '~') then
      Result := Result + C;
  end;
  Result := Trim(Result);
end;

function IsProgressNoise(const Value: String): Boolean;
begin
  Result := (Value = '') or (Copy(Value, 1, 17) = 'flashserver-setup') or
    (Copy(Value, 1, 7) = 'System:') or (Copy(Value, 1, 4) = 'Log:') or
    (Copy(Value, 1, 15) = 'Windows must be') or (Copy(Value, 1, 5) = 'DONE ');
end;

{ Returns the last MaxLines useful lines of the progress file. }
procedure AddProgressLine(Lines: TStringList; const Raw: String; MaxLines: Integer);
var
  T: String;
begin
  T := CleanProgressLine(Raw);
  if IsProgressNoise(T) then
    Exit;
  if Length(T) > 120 then
    T := Copy(T, 1, 117) + '...';
  Lines.Add(T);
  while Lines.Count > MaxLines do
    Lines.Delete(0);
end;

{ Returns the last MaxLines useful lines of the progress file. }
function ProgressTail(const S: String; MaxLines: Integer): String;
var
  I, StartPos: Integer;
  Lines: TStringList;
begin
  Lines := TStringList.Create;
  try
    StartPos := 1;
    for I := 1 to Length(S) do
    begin
      if (S[I] = #10) or (S[I] = #13) then
      begin
        AddProgressLine(Lines, Copy(S, StartPos, I - StartPos), MaxLines);
        StartPos := I + 1;
      end;
    end;
    AddProgressLine(Lines, Copy(S, StartPos, Length(S) - StartPos + 1), MaxLines);
    Result := Lines.Text;
  finally
    Lines.Free;
  end;
end;

{ Parses the last "[n/total] step ... ok" line and the final "DONE <code>"
  line written by flashserver-setup --progress-file. }
procedure ParseProgress(const S: String; var Step, Total: Integer;
  var StepText: String; var StepDone, HasDone: Boolean; var DoneCode: Integer);
var
  I, N, StartPos: Integer;
  Num: String;
begin
  Step := 0;
  Total := 0;
  StepText := '';
  StepDone := False;
  HasDone := False;
  DoneCode := -1;
  I := 1;
  while I <= Length(S) do
  begin
    if S[I] = '[' then
    begin
      N := I + 1;
      StartPos := N;
      while (N <= Length(S)) and (S[N] >= '0') and (S[N] <= '9') do
        Inc(N);
      Num := Copy(S, StartPos, N - StartPos);
      if (Num <> '') and (N <= Length(S)) and (S[N] = '/') then
      begin
        Step := StrToIntDef(Num, 0);
        Inc(N);
        StartPos := N;
        while (N <= Length(S)) and (S[N] >= '0') and (S[N] <= '9') do
          Inc(N);
        Num := Copy(S, StartPos, N - StartPos);
        if (Num <> '') and (N <= Length(S)) and (S[N] = ']') then
        begin
          Total := StrToIntDef(Num, 0);
          Inc(N);
          while (N <= Length(S)) and (S[N] = ' ') do
            Inc(N);
          StartPos := N;
          while (N <= Length(S)) and (S[N] <> #13) and (S[N] <> #10) do
            Inc(N);
          StepText := TrimRight(Copy(S, StartPos, N - StartPos));
          StepDone := False;
          if (Length(StepText) >= 3) and
             (Copy(StepText, Length(StepText) - 2, 3) = ' ok') then
          begin
            StepDone := True;
            StepText := TrimRight(Copy(StepText, 1, Length(StepText) - 3));
          end
          else if (Length(StepText) >= 7) and
             (Copy(StepText, Length(StepText) - 6, 7) = ' FAILED') then
          begin
            StepText := TrimRight(Copy(StepText, 1, Length(StepText) - 7));
          end;
          if (Length(StepText) >= 4) and
             (Copy(StepText, Length(StepText) - 3, 4) = ' ...') then
            StepText := TrimRight(Copy(StepText, 1, Length(StepText) - 4));
          I := N;
          Continue;
        end;
      end;
      I := N + 1;
    end
    else if (S[I] = 'P') and (Copy(S, I, 6) = 'PHASE ') and
            ((I = 1) or (S[I - 1] = #10)) then
    begin
      { PHASE <name> <percent>: the setup engine reports stable progress even
        when the human-readable step lines are not available yet. }
      N := I + 6;
      StartPos := N;
      while (N <= Length(S)) and (S[N] <> ' ') and (S[N] <> #13) and (S[N] <> #10) do
        Inc(N);
      StepText := Copy(S, StartPos, N - StartPos);
      while (N <= Length(S)) and (S[N] = ' ') do
        Inc(N);
      StartPos := N;
      while (N <= Length(S)) and (S[N] >= '0') and (S[N] <= '9') do
        Inc(N);
      Num := Copy(S, StartPos, N - StartPos);
      if Num <> '' then
      begin
        Step := StrToIntDef(Num, 0);
        Total := 100;
        StepDone := False;
      end;
      I := N;
    end
    else if (S[I] = 'D') and (Copy(S, I, 5) = 'DONE ') and
            ((I = 1) or (S[I - 1] = #10)) then
    begin
      N := I + 5;
      StartPos := N;
      while (N <= Length(S)) and (S[N] >= '0') and (S[N] <= '9') do
        Inc(N);
      Num := Copy(S, StartPos, N - StartPos);
      if Num <> '' then
      begin
        DoneCode := StrToIntDef(Num, -1);
        HasDone := True;
      end;
      I := N;
    end
    else
      Inc(I);
  end;
end;

function LoadProgress(const Path: String; var Step, Total: Integer;
  var StepText: String; var StepDone, HasDone: Boolean;
  var DoneCode: Integer; var LogText: String): Boolean;
var
  S: String;
  A: AnsiString;
  NewStep, NewTotal, NewDoneCode: Integer;
  NewStepText: String;
  NewStepDone, NewHasDone: Boolean;
begin
  Result := LoadStringFromFile(Path, A);
  if not Result then
    Exit;
  S := A;
  ParseProgress(S, NewStep, NewTotal, NewStepText, NewStepDone, NewHasDone, NewDoneCode);
  Step := NewStep;
  Total := NewTotal;
  StepText := NewStepText;
  StepDone := NewStepDone;
  HasDone := NewHasDone;
  DoneCode := NewDoneCode;
  LogText := ProgressTail(S, 7);
end;

function Utf8ToUnicode(const A: AnsiString): String;
var
  I, N, CP: Integer;
  B: Byte;
begin
  Result := '';
  I := 1;
  N := Length(A);
  while I <= N do
  begin
    B := Ord(A[I]);
    if B < $80 then
    begin
      CP := B;
      Inc(I);
    end
    else if (B and $E0) = $C0 then
    begin
      CP := (B and $1F) shl 6;
      Inc(I);
      if I <= N then begin CP := CP or (Ord(A[I]) and $3F); Inc(I); end;
    end
    else if (B and $F0) = $E0 then
    begin
      CP := (B and $0F) shl 12;
      Inc(I);
      if I <= N then begin CP := CP or ((Ord(A[I]) and $3F) shl 6); Inc(I); end;
      if I <= N then begin CP := CP or (Ord(A[I]) and $3F); Inc(I); end;
    end
    else if (B and $F8) = $F0 then
    begin
      CP := (B and $07) shl 18;
      Inc(I);
      if I <= N then begin CP := CP or ((Ord(A[I]) and $3F) shl 12); Inc(I); end;
      if I <= N then begin CP := CP or ((Ord(A[I]) and $3F) shl 6); Inc(I); end;
      if I <= N then begin CP := CP or (Ord(A[I]) and $3F); Inc(I); end;
    end
    else
    begin
      Inc(I);
      Continue;
    end;
    if CP <= $FFFF then
      Result := Result + Chr(CP)
    else if CP <= $10FFFF then
    begin
      CP := CP - $10000;
      Result := Result + Chr($D800 + (CP shr 10)) + Chr($DC00 + (CP and $3FF));
    end;
  end;
end;

function ClientAPIURL: String;
var
  A: AnsiString;
  S: String;
begin
  Result := 'http://127.0.0.1:8790';
  if ReadStateFile('api-url.txt', A) then
  begin
    S := Trim(String(A));
    if (Copy(S, 1, 7) = 'http://') or (Copy(S, 1, 8) = 'https://') then
      Result := S;
  end;
end;

function WSLDistroName: String;
var
  A: AnsiString;
  S: String;
begin
  Result := 'Ubuntu';
  if ReadStateFile('distro.txt', A) then
  begin
    S := Trim(String(A));
    if S <> '' then
      Result := S;
  end;
end;

function RunEnvironmentSetup: Boolean;
var
  ResultCode, Step, Total, DoneCode, Attempts, CancelWaitAttempts: Integer;
  StepText, Detail, ProgressPath, DonePath, LogPath, ProgressLog, LastLog: String;
  ProbePath: String;
  StepDone, HasDone, Started, LastDone, CancelWaitTimedOut: Boolean;
  DStep, DTotal, DDoneCode: Integer;
  DStepText, DLogText, DoneFlag: String;
  DStepDone, DHasDone: Boolean;
  LastTraceStep: Integer;
  LastTraceDone: Boolean;
  LastStep: Integer;
  LastText: String;
  WSLArgs: String;
  Elapsed, LastElapsed: Integer;
begin
  Result := False;
  SetupError := '';
  SetupReboot := False;
  SetupRunning := False;
  ProgressCancelled := False;
  CancelWaitStarted := False;
  CancelRequestSent := False;
  CancelWaitTimedOut := False;
  CancelWaitAttempts := 0;
  LastElapsed := -1;
  ProgressPath := ExpandConstant('{tmp}\flashserver-progress-') +
    IntToStr(SetupGetCurrentProcessId) + '.txt';
  DonePath := ProgressPath + '.done';
  LogPath := StateDir + '\logs\setup.log';
  // Keep the cancellation channel outside the state directory: creating
  // %LOCALAPPDATA%\flashcli-desktop here would suppress the setup engine's
  // one-time migration from the legacy %LOCALAPPDATA%\FlashServer directory.
  CancelPath := ExpandConstant('{tmp}\flashcli-cancel-') +
    GetDateTimeString('yyyymmddhhnnss', #0, #0) + '-' +
    IntToStr(SetupGetCurrentProcessId) + '.txt';
  ProbePath := CancelPath + '.probe';
  DeleteFile(ProgressPath);
  DeleteFile(DonePath);
  WSLArgs := CustomWSLDirArg('');
  if (WSLArgs = '') and (Trim(WSLDirPage.Values[0]) <> '') then
  begin
    WSLArgs := ' --wsl-dir "' + WSLDirPage.Values[0] + '"';
    if CompareText(Trim(WSLDirPage.Values[0]), DefaultWSLDir) = 0 then
      WSLArgs := WSLArgs + ' --wsl-dir-default';
  end;
  WSLArgs := WSLArgs + CustomDistroArg('') + CustomDistroRootfsArg('');
  if FileExists(CancelPath) or FileExists(ProbePath) or
     (not SaveStringToFile(ProbePath, 'probe', False)) then
  begin
    SetupError := 'Cannot create the setup cancellation channel in the temporary directory.';
    Exit;
  end;
  DeleteFile(ProbePath);
  if WSLShutdownConsent.Checked then
    WSLArgs := WSLArgs + ' --allow-global-wsl-shutdown';

  ProgressPage.Msg1Label.Caption :=
    'Preparing the flashcli-desktop environment' + #13#10#13#10 +
    'Checking WSL2 and Ubuntu. On a new PC this can take several minutes.';
  ProgressPage.Msg2Label.Visible := False;
  ProgressPage.SetProgress(0, 800);
  ProgressPage.Show;
  LayoutProgressPage;
  ProgressCancelButton.Visible := True;
  ProgressCancelButton.Enabled := True;
  try
    Started := Exec(
      ExpandConstant('{app}\payload\flashserver-setup.exe'),
      '--backend wsl --bin-dir "' + ExpandConstant('{app}\payload') + '" --agent' + WSLArgs +
        ' --progress-file "' + ProgressPath + '" --cancel-file "' + CancelPath + '"',
      ExpandConstant('{app}'), SW_HIDE, ewNoWait, ResultCode);
    if not Started then
      SetupError := 'Could not start flashserver-setup.exe.'
    else
    begin
      SetupRunning := True;
      Attempts := 0;
      Step := 0;
      Total := 0;
      StepText := '';
      StepDone := False;
      HasDone := False;
      DoneCode := -1;
      ProgressLog := '';
      LastStep := 0;
      LastText := '';
      LastLog := '';
      LastDone := False;
      LastTraceStep := -1;
      LastTraceDone := False;
      while True do
      begin
        LoadProgress(ProgressPath, Step, Total, StepText, StepDone, HasDone,
          DoneCode, ProgressLog);
        if not HasDone then
        begin
          DStep := 0;
          DTotal := 0;
          DStepText := '';
          DStepDone := False;
          DHasDone := False;
          DDoneCode := -1;
          DLogText := '';
          LoadProgress(DonePath, DStep, DTotal, DStepText, DStepDone, DHasDone,
            DDoneCode, DLogText);
          if DHasDone then
          begin
            HasDone := True;
            DoneCode := DDoneCode;
            if DLogText <> '' then
              ProgressLog := DLogText;
          end;
        end;
        if HasDone then
          Break;
        if CancelWaitStarted then
        begin
          if CancelRequestSent then
            ProgressPage.Msg1Label.Caption := 'Cancellation requested.' + #13#10#13#10 +
              'Waiting for the setup engine to report the active WSL or Store operation.' + #13#10 +
              'Log: ' + LogPath
          else
            ProgressPage.Msg1Label.Caption := 'Cancellation could not be sent.' + #13#10#13#10 +
              'Waiting briefly for the setup engine. It will not be terminated by this installer.' + #13#10 +
              'Log: ' + LogPath;
          Sleep(250);
          Inc(CancelWaitAttempts);
          if CancelWaitAttempts >= 1200 then
          begin
            CancelWaitTimedOut := True;
            SetupRunning := False;
            SetupError := 'The setup engine did not acknowledge cancellation within five minutes. It was left running so an active WSL operation would not be interrupted.';
            Break;
          end;
          Continue;
        end;
        Elapsed := Attempts div 4;
        if (Step > 0) and (Total > 0) then
        begin
          if (Step <> LastTraceStep) or (StepDone <> LastTraceDone) then
          begin
            if StepDone then
              DoneFlag := '1'
            else
              DoneFlag := '0';
            Log('flashcli-progress step=' + IntToStr(Step) + '/' + IntToStr(Total) +
              ' done=' + DoneFlag);
            LastTraceStep := Step;
            LastTraceDone := StepDone;
          end;
          if (Step <> LastStep) or (StepText <> LastText) or
             (StepDone <> LastDone) or (ProgressLog <> LastLog) or
             (Elapsed <> LastElapsed) then
          begin
            Detail := 'Step ' + IntToStr(Step) + ' of ' + IntToStr(Total) + ': ' + StepText;
            if StepDone then
              Detail := Detail + ' (done)'
            else
              Detail := Detail + ' (' + IntToStr(Elapsed) + 's)';
            if ProgressLog <> '' then
              ProgressPage.Msg1Label.Caption := Detail + #13#10#13#10 + ProgressLog
            else
              ProgressPage.Msg1Label.Caption := Detail + #13#10#13#10 +
                'This can take several minutes on first install.';
            LastStep := Step;
            LastText := StepText;
            LastDone := StepDone;
            LastLog := ProgressLog;
            LastElapsed := Elapsed;
          end;
          if StepDone then
            ProgressPage.SetProgress(Step * 100, Total * 100)
          else
            ProgressPage.SetProgress((Step - 1) * 100 + 50, Total * 100);
        end
        else if Elapsed <> LastElapsed then
        begin
          ProgressPage.Msg1Label.Caption :=
            'Preparing the flashcli-desktop environment (' + IntToStr(Elapsed) + 's)' + CrLf +
            CrLf + 'Starting the setup engine...' + CrLf +
            'Log: ' + LogPath;
          ProgressPage.SetProgress(0, 800);
          LastElapsed := Elapsed;
        end;
        Sleep(250);
        Inc(Attempts);
        if Attempts > 21600 then
        begin
          RequestSetupCancel;
          CancelWaitAttempts := 0;
          Continue;
        end;
      end;
      if HasDone then
        SetupRunning := False;

      if (SetupError = '') and (not ProgressCancelled) then
      begin
        if DoneCode = 3 then
        begin
          SetupReboot := True;
          ProgressPage.Msg1Label.Caption := 'Restart required' + #13#10#13#10 +
            'WSL2 was enabled. Restart Windows, then run Setup again.';
          ProgressPage.SetProgress(800, 800);
          Sleep(1500);
        end
        else if DoneCode <> 0 then
          SetupError := 'flashserver-setup.exe failed (exit code ' +
            IntToStr(DoneCode) + ').'
        else
        begin
          ProgressPage.Msg1Label.Caption := 'Verifying the flashcli-desktop environment' +
            CrLf + CrLf + 'Checking the systemd service and the local API...';
          ProgressPage.SetProgress(800, 800);
          // The setup engine already waited for systemd and /health and printed
          // DONE 0. Do not repeat the WSL check from the 32-bit installer:
          // sysnative/WSL resolution can produce a false negative.
          Sleep(500);
          ProgressPage.Msg1Label.Caption := 'flashcli-desktop is ready' + #13#10#13#10 +
            'The service is active and the local API responded during setup.';
          ProgressPage.SetProgress(800, 800);
          Sleep(700);
          Result := True;
        end;
      end;
    end;
  finally
    ProgressCancelButton.Visible := False;
    ProgressPage.Hide;
    if ProgressPath <> '' then
    begin
      DeleteFile(ProgressPath);
      DeleteFile(DonePath);
    end;
  end;

  if CancelWaitTimedOut then
  begin
    if CancelRequestSent then
      MsgBox('The setup engine did not acknowledge cancellation within five minutes. It was left running so an active WSL or Store operation would not be terminated.' + #13#10#13#10 +
        'Wait for it to finish and review the log before retrying: ' + LogPath,
        mbInformation, MB_OK)
    else
      MsgBox('The cancellation request could not be sent and the setup engine did not finish within five minutes. It was left running so an active WSL or Store operation would not be terminated.' + #13#10#13#10 +
        'Wait for it to finish and review the log before retrying: ' + LogPath,
        mbInformation, MB_OK);
    Abort;
  end;
  if ProgressCancelled then
  begin
    if HasDone then
      MsgBox('The setup engine acknowledged cancellation and reported its final status.' + #13#10#13#10 +
        'Review the log before running Setup again: ' + LogPath,
        mbInformation, MB_OK);
    Abort;
  end;
  if SetupReboot then
    MsgBox('WSL2 has been enabled, but Windows must be restarted before Ubuntu can be installed.' + #13#10#13#10 +
      'Restart the computer, then run flashcli-desktop Setup again to finish the installation.',
      mbInformation, MB_OK)
  else if not Result then
  begin
    if SetupError = '' then
      SetupError := 'flashcli-desktop setup did not complete.';
    SetupError := SetupError + #13#10#13#10 +
      'Review the full setup diagnostics at:' + #13#10 + LogPath;
    MsgBox(SetupError, mbError, MB_OK);
  end;
end;

procedure CleanupPreviousFlavor;
var
  ResultCode, Attempts, CleanupCode, Step, Total, Percent: Integer;
  LogPath, ProgressPath, DonePath, Wrapper, Script, Args, Tail, DoneText: String;
  CleanupHelper, StepText, InitialTail, CleanupDir, ExtractedHelper: String;
  A: AnsiString;
  HasDone, StepDone, Started: Boolean;
  ProgressLog, LastTail: String;
begin
  if not OtherFlavorPresent then
    Exit;
  if (OtherUninstaller = '') or not FileExists(OtherUninstaller) then
  begin
    MsgBox('The previous native Windows installation uninstaller could not be found. Uninstall it manually and retry.',
      mbError, MB_OK);
    Abort;
  end;
  LogPath := StateDir + '\logs\setup.log';
  // The elevated installer delegates the per-user uninstaller to the original
  // token. Inno's protected {tmp} is not writable by that token, so keep the
  // wrapper, progress file and completion marker in the user's state logs.
  CleanupDir := StateDir + '\logs';
  ForceDirectories(CleanupDir);
  DonePath := CleanupDir + '\flashcli-old-uninstaller-' +
    IntToStr(SetupGetCurrentProcessId) + '.done';
  Wrapper := CleanupDir + '\flashcli-run-old-uninstaller.ps1';
  ProgressPath := CleanupDir + '\flashcli-cleanup-progress-' +
    IntToStr(SetupGetCurrentProcessId) + '.txt';
  CleanupHelper := CleanupDir + '\flashcli-cleanup-setup.exe';
  InitialTail := '';
  if LoadStringFromFile(LogPath, A) then
    InitialTail := ProgressTail(String(A), 10);
  DeleteFile(DonePath);
  DeleteFile(ProgressPath);
  DeleteFile(CleanupHelper);
  ProgressPage.Msg2Label.Visible := False;
  ProgressPage.ProgressBar.Style := npbstNormal;
  ProgressPage.SetProgress(1, 100);
  ProgressCancelButton.Visible := False;
  ProgressPage.Msg1Label.Caption :=
    'Removing previous native Windows installation...' + CrLf + CrLf +
    'Stage 1 of 2: removing the previous program.' + CrLf +
    'Waiting for the previous uninstaller to write log lines...';
  ProgressPage.Show;
  LayoutProgressPage;
  try
    Script := 'param([string]$Exe,[string]$Arguments,[string]$WorkingDirectory,[string]$Done)' + CrLf +
      '$ErrorActionPreference = ''Stop''' + CrLf +
      'Set-Content -LiteralPath ($Done + ''.started'') -Value ''started'' -Encoding ASCII' + CrLf +
      'try {' + CrLf +
      '  $p = Start-Process -FilePath $Exe -ArgumentList $Arguments -WorkingDirectory $WorkingDirectory -WindowStyle Hidden -PassThru' + CrLf +
      '  $p.WaitForExit()' + CrLf +
      '  $code = $p.ExitCode' + CrLf +
      '  Set-Content -LiteralPath ($Done + ''.tmp'') -Value $code -Encoding ASCII' + CrLf +
      '  Move-Item -LiteralPath ($Done + ''.tmp'') -Destination $Done -Force' + CrLf +
      '} catch {' + CrLf +
      '  $msg = $_.Exception.Message' + CrLf +
      '  Set-Content -LiteralPath $Done -Value (''ERROR '' + $msg) -Encoding UTF8' + CrLf +
      '  exit 2' + CrLf +
      '}';
    if not SaveStringToFile(Wrapper, Script, False) then
    begin
      MsgBox('Could not create the previous-uninstaller helper in the state log directory.', mbError, MB_OK);
      Abort;
    end;
    Args := '-NoProfile -ExecutionPolicy Bypass -File "' + Wrapper + '" -Exe "' +
      OtherUninstaller + '" -Arguments "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART" -WorkingDirectory "' +
      OtherInstallDir + '" -Done "' + DonePath + '"';
    // Keep the per-user native uninstaller at the original (non-elevated) token.
    Started := ShellExecAsOriginalUser('open',
      ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
      Args, CleanupDir, SW_HIDE, ewNoWait, ResultCode);
    if not Started then
    begin
      MsgBox('Could not start the previous native uninstaller helper.', mbError, MB_OK);
      Abort;
    end;
    Attempts := 0;
    LastTail := '';
    repeat
      Sleep(250);
      Inc(Attempts);
      if (Attempts = 80) and not FileExists(DonePath + '.started') then
      begin
        MsgBox('The previous native uninstaller helper did not start. Check that Windows PowerShell is available, then retry.',
          mbError, MB_OK);
        Abort;
      end;
      Tail := '';
      if LoadStringFromFile(LogPath, A) then
        Tail := ProgressTail(String(A), 10);
      if (InitialTail <> '') and (Tail = InitialTail) then
        Tail := 'Waiting for the previous uninstaller to write new log lines...';
      Percent := 5 + (Attempts div 2);
      if Percent > 45 then
        Percent := 45;
      if (Tail <> LastTail) or ((Attempts mod 4) = 0) then
      begin
        ProgressPage.Msg1Label.Caption :=
          'Removing previous native Windows installation...' + CrLf +
          'Stage 1 of 2: removing the previous program (' + IntToStr(Percent) + '%, ' +
          IntToStr(Attempts div 4) + 's elapsed)' + CrLf + CrLf + Tail;
        LastTail := Tail;
      end;
      ProgressPage.SetProgress(Percent, 100);
      if Attempts > 7200 then
      begin
        MsgBox('The previous uninstaller did not finish within 30 minutes. Review ' + LogPath,
          mbError, MB_OK);
        Abort;
      end;
    until FileExists(DonePath);
    CleanupCode := -1;
    DoneText := '';
    if LoadStringFromFile(DonePath, A) then
    begin
      DoneText := Trim(String(A));
      CleanupCode := StrToIntDef(DoneText, -1);
    end;
    DeleteFile(DonePath);
    DeleteFile(Wrapper);
    if CleanupCode <> 0 then
    begin
      MsgBox('The previous native uninstaller failed (exit code ' + IntToStr(CleanupCode) + ').' + CrLf + CrLf +
        DoneText + CrLf + 'Full log: ' + LogPath, mbError, MB_OK);
      Abort;
    end;
    if OtherNativeFlavorInstalled then
    begin
      MsgBox('The previous native uninstaller did not finish; uninstall it manually and retry.',
        mbError, MB_OK);
      Abort;
    end;

    if OtherPurgeData then
    begin
      ExtractTemporaryFile('flashserver-setup-windows-amd64.exe');
      ExtractedHelper := ExpandConstant('{tmp}\flashserver-setup-windows-amd64.exe');
      if not FileExists(ExtractedHelper) or not CopyFile(ExtractedHelper, CleanupHelper, False) then
      begin
        MsgBox('Could not stage the previous-data cleanup helper.', mbError, MB_OK);
        Abort;
      end;
      ProgressPage.ProgressBar.Style := npbstNormal;
      ProgressPage.SetProgress(50, 100);
      ProgressPage.Msg1Label.Caption :=
        'Removing previous native installation data...' + CrLf + CrLf +
        'Stage 2 of 2: models, weights, runtimes, CLI and client settings.' + CrLf + 'Live log:';
      Args := '--uninstall --backend native --purge-models --purge-settings --remove-cli' +
        ' --progress-file "' + ProgressPath + '"';
      Started := ShellExecAsOriginalUser('open', CleanupHelper, Args, CleanupDir,
        SW_HIDE, ewNoWait, ResultCode);
      if not Started then
      begin
        MsgBox('Could not start the previous native data cleanup.', mbError, MB_OK);
        Abort;
      end;
      Attempts := 0;
      Step := 0; Total := 0; CleanupCode := -1;
      HasDone := False;
      LastTail := '';
      while not HasDone do
      begin
        StepText := '';
        StepDone := False;
        ProgressLog := '';
        LoadProgress(ProgressPath, Step, Total, StepText, StepDone, HasDone,
          CleanupCode, ProgressLog);
        Tail := ProgressLog;
        if (Tail <> LastTail) or ((Attempts mod 4) = 0) then
        begin
          if Total > 0 then
            Percent := 50 + (Step * 50) div Total
          else
            Percent := 50;
          if Percent > 100 then
            Percent := 100;
          ProgressPage.Msg1Label.Caption :=
            'Removing previous native installation data...' + CrLf +
            'Stage 2 of 2 (' + IntToStr(Percent) + '%, step ' + IntToStr(Step) + ' of ' +
            IntToStr(Total) + '): ' + StepText + CrLf + CrLf + Tail;
          ProgressPage.SetProgress(Percent, 100);
          LastTail := Tail;
        end;
        Sleep(250);
        Inc(Attempts);
        if Attempts > 7200 then
        begin
          MsgBox('The previous native data cleanup did not finish within 30 minutes. Review ' + LogPath,
            mbError, MB_OK);
          Abort;
        end;
      end;
      DeleteFile(ProgressPath);
      DeleteFile(ProgressPath + '.done');
      if CleanupCode <> 0 then
      begin
        MsgBox('The previous native data cleanup failed (exit code ' + IntToStr(CleanupCode) + ').' + CrLf +
          CrLf + ProgressLog + CrLf + 'Full log: ' + LogPath, mbError, MB_OK);
        Abort;
      end;
    end;
  finally
    DeleteFile(DonePath);
    DeleteFile(DonePath + '.started');
    DeleteFile(Wrapper);
    DeleteFile(CleanupHelper);
    DeleteFile(ProgressPath);
    DeleteFile(ProgressPath + '.done');
    ProgressCancelButton.Visible := False;
    ProgressPage.ProgressBar.Style := npbstNormal;
    ProgressPage.Hide;
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  ResultCode: Integer;
begin
  if CurStep = ssInstall then
  begin
    if OtherFlavorPresent then
      CleanupPreviousFlavor;
    // The client may still be running from a previous version. Restart Manager
    // does not detect it, and Windows keeps the old image alive when the exe is
    // replaced, so close it before the files are copied.
#ifndef ServerOnly
    Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM flashcli-desktop.exe', '',
      SW_HIDE, ewWaitUntilTerminated, ResultCode);
#endif
  end;
  if CurStep = ssPostInstall then
    SetupOK := RunEnvironmentSetup;
end;

procedure InitializeWizard;
var
  ConsentExplanation: TNewStaticText;
begin
  if OtherFlavorPresent then
  begin
    ConflictPage := CreateInputOptionPage(wpWelcome,
      'Existing native Windows FlashServer installation',
      'A native Windows FlashServer installation is present.' + CrLf +
      'Uninstall it and install the Windows + WSL version instead?',
      'Choose how to continue, then click Next.', True, False);
    ConflictPage.Add('Uninstall the native Windows installation and install the Windows + WSL version');
    ConflictPage.Add('Keep the existing native Windows installation and exit Setup (click Cancel)');
    ConflictPage.SelectedValueIndex := 0;

    DataPage := CreateInputOptionPage(ConflictPage.ID,
      'Previous installation data',
      'Also delete the previous installation''s data?',
      'Choose whether to remove data while uninstalling the old program.', True, False);
    DataPage.Add('Yes: also delete models, weights, runtimes, CLI and client settings');
    DataPage.Add('No: keep the data and remove only the old program');
    DataPage.SelectedValueIndex := 0;
  end;

  ProgressPage := CreateOutputProgressPage('Setting up {#ProductName}',
    '{#ProductName} runs inside WSL2. Setup installs Ubuntu and the resident service.');
  { The stock output page has two one-line labels. Turn the first one into a
    multi-line log view and move the progress bar below it. }
  ProgressPage.Msg1Label.AutoSize := False;
  ProgressPage.Msg1Label.WordWrap := True;
  ProgressPage.Msg1Label.Height := ScaleY(170);
  ProgressPage.Msg2Label.Visible := False;
  ProgressPage.ProgressBar.Top := ScaleY(178);

  ProgressCancelButton := TNewButton.Create(WizardForm);
  ProgressCancelButton.Parent := ProgressPage.Msg1Label.Parent;
  ProgressCancelButton.Caption := 'Cancel';
  ProgressCancelButton.Width := ScaleX(88);
  ProgressCancelButton.Height := ScaleY(26);
  ProgressCancelButton.OnClick := @ProgressCancelClick;
  ProgressCancelButton.Visible := False;
  LayoutProgressPage;

  WSLDirPage := CreateInputDirPage(wpSelectDir,
    'WSL data directory',
    'Where should the Ubuntu virtual disk live?',
    '{#ProductName} runs inside WSL2. The Ubuntu disk holds model weights and runtimes, so choose a drive with at least 30 GB free. The default is a sibling of the installation directory (flashcli-desktop-wsl), or %LOCALAPPDATA%\flashcli-desktop-wsl when installing under Program Files; leave it empty to keep the WSL default.',
    False, '');
  WSLDirPage.Add('WSL data directory (leave empty for the WSL default):');
  WSLShutdownConsent := TNewCheckBox.Create(WSLDirPage);
  WSLShutdownConsent.Parent := WSLDirPage.Surface;
  WSLShutdownConsent.Left := ScaleX(0);
  WSLShutdownConsent.Top := ScaleY(160);
  WSLShutdownConsent.Width := WSLDirPage.Surface.Width;
  WSLShutdownConsent.Height := ScaleY(26);
  WSLShutdownConsent.Caption := 'I authorize stopping all running WSL distributions if a move fails.';
  WSLShutdownConsent.Checked := False;
  ConsentExplanation := TNewStaticText.Create(WSLDirPage);
  ConsentExplanation.Parent := WSLDirPage.Surface;
  ConsentExplanation.Left := ScaleX(22);
  ConsentExplanation.Top := ScaleY(188);
  ConsentExplanation.Width := WSLDirPage.Surface.Width - ScaleX(22);
  ConsentExplanation.Height := ScaleY(48);
  ConsentExplanation.AutoSize := False;
  ConsentExplanation.WordWrap := True;
  ConsentExplanation.Caption := 'This can end running processes in other WSL distributions. The option is used only after a target-only move fails.';
end;

function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := False;
  if not OtherFlavorPresent then
    Exit;
  if (PageID = DataPage.ID) and (ConflictPage.SelectedValueIndex <> 0) then
    Result := True;
end;

function NextButtonClick(CurPageID: Integer): Boolean;
begin
  Result := True;
  if OtherFlavorPresent then
    if (CurPageID = ConflictPage.ID) and (ConflictPage.SelectedValueIndex <> 0) then
      Result := False;
end;

function DefaultWSLDir: String;
var
  Base: String;
begin
  Base := AddBackslash(ExtractFileDir(WizardDirValue));
  if Pos('\PROGRAM FILES', Uppercase(Base)) > 0 then
    Result := ExpandConstant('{localappdata}') + '\flashcli-desktop-wsl'
  else
    Result := Base + 'flashcli-desktop-wsl';
end;

procedure CurPageChanged(CurPageID: Integer);
begin
  if CurPageID = WSLDirPage.ID then
  begin
    if Trim(WSLDirPage.Values[0]) = '' then
      WSLDirPage.Values[0] := DefaultWSLDir;
  end
  else if CurPageID = wpFinished then
  begin
    if SetupReboot then
      WizardForm.FinishedLabel.Caption :=
        'Windows must be restarted to finish enabling WSL2.' + #13#10 + #13#10 +
        'Restart the computer, then run {#ProductName} Setup again. The second run installs Ubuntu, ' +
        'the service, and verifies readiness.'
    else if SetupOK then
      WizardForm.FinishedLabel.Caption :=
        '{#ProductName} is installed and ready.' + #13#10 + #13#10 +
        'Environment: WSL2 + Ubuntu + systemd service (verified)' + #13#10 +
        'Health: ' + ClientAPIURL + '/health' + #13#10 +
        'API docs: ' + ClientAPIURL + '/docs'
    else
      WizardForm.FinishedLabel.Caption :=
        '{#ProductName} installation needs attention.' + #13#10 + #13#10 +
        'Check ' + StateDir + '\logs\setup.log and run the installer again.';
  end;
end;

[Messages]
WelcomeLabel2=This will install {#ProductName}, enable WSL2/Ubuntu when missing, and configure the resident model scheduler.%n%nAdministrator privileges and internet access are required. Enabling WSL2 may require one restart.
FinishedHeadingLabel={#ProductName} Setup
#ifdef ServerOnly
FinishedLabel={#ProductName} is installed and its service has been started.%n%nControl it through the Agent API or the WSL CLI; API docs are at http://localhost:8790/docs.
#else
FinishedLabel={#ProductName} is installed and its service has been started.%n%nThe desktop client is opened automatically; API docs are at http://localhost:8790/docs.
#endif
