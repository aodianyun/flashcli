; flashcli-desktop Windows native installer (Inno Setup 6.6+).
;
; This is the default Windows package: it installs the native Windows runtime
; for the current user (no WSL dependency, no administrator permissions).
; The Windows+WSL package is built separately as
; flashcli-desktop-setup-windows-wsl-amd64.exe.

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#ifndef PayloadDir
  #define PayloadDir "..\..\dist\go"
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist\windows"
#endif
#ifndef ServerOnly
  #define ProductName "flashcli-desktop"
  #define NativeAppId "{{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E23}"
  #define NativeOutput "flashcli-desktop-setup-windows-amd64"
#else
  #define ProductName "flashcli-server"
  #define NativeAppId "{{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E24}"
  #define NativeOutput "flashcli-server-setup-windows-amd64"
#endif

[Setup]
AppId={#NativeAppId}
AppName={#ProductName}
DefaultDirName={localappdata}\Programs\flashcli-server
DefaultGroupName={#ProductName}
OutputBaseFilename={#NativeOutput}
UninstallDisplayIcon={app}\payload\flashserver-setup.exe
AppVersion={#AppVersion}
SetupIconFile=flashcli-desktop.ico
AppPublisher=FlashHub
AppPublisherURL=https://flashhub.top
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
DisableDirPage=no
UsePreviousAppDir=yes
ArchitecturesAllowed=x64
ArchitecturesInstallIn64BitMode=x64
OutputDir={#OutputDir}
Compression=lzma
SolidCompression=yes
WizardStyle=modern
SetupLogging=yes
CloseApplications=yes
RestartApplications=no

[Files]
Source: "{#PayloadDir}\flashserver-setup-windows-amd64.exe"; DestDir: "{app}\payload"; DestName: "flashserver-setup.exe"; Flags: ignoreversion
Source: "{#PayloadDir}\flashserver-agent-windows-amd64.exe"; DestDir: "{app}\payload"; Flags: ignoreversion
Source: "{#PayloadDir}\flashcli-windows-amd64.exe"; DestDir: "{app}\payload"; Flags: ignoreversion
Source: "{#PayloadDir}\flashserver-windows-amd64.exe"; DestDir: "{app}\payload"; Flags: ignoreversion
#ifndef ServerOnly
Source: "{#PayloadDir}\flashcli-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
#endif
Source: "{#PayloadDir}\flashcli_bundle-*.whl"; DestDir: "{app}\payload"; Flags: ignoreversion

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
function GetCurrentProcessId: Cardinal; external 'GetCurrentProcessId@kernel32.dll stdcall';

const
  CrLf = #13#10;

var
  SetupOK: Boolean;
  SetupError: String;
  SetupRunning: Boolean;
  ProgressPage: TOutputProgressWizardPage;
  ProgressCancelButton: TNewButton;
  ProgressCancelled: Boolean;
  CancelPath: String;
  UninstallForm: TSetupForm;
  CbAll, CbModels, CbCli, CbSettings: TCheckBox;
  PurgeModels: Boolean;
  RemoveCLI: Boolean;
  PurgeSettings: Boolean;
  OtherUninstaller: String;
  OtherInstallDir: String;
  OtherIsWSL: Boolean;
  OtherPurgeData: Boolean;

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

function GetPurgeArgs(Param: String): String;
begin
  Result := '';
  if PurgeModels then
    Result := Result + ' --purge-models';
  if RemoveCLI then
    Result := Result + ' --remove-cli';
  if PurgeSettings then
    Result := Result + ' --purge-settings';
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

function FindOtherFlavor: Boolean;
var
  Keys: array[0..1] of String;
  I: Integer;
  InstallLocation, UninstallString: String;
begin
  Result := False;
  OtherUninstaller := '';
  OtherInstallDir := '';
  OtherIsWSL := False;
  Keys[0] := 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E21}_is1';
  Keys[1] := 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E22}_is1';
  for I := 0 to 1 do
  begin
    InstallLocation := RegValue(Keys[I], 'InstallLocation');
    UninstallString := RegValue(Keys[I], 'UninstallString');
    if UninstallString <> '' then
    begin
      OtherUninstaller := RemoveQuotes(UninstallString);
      OtherInstallDir := InstallLocation;
      OtherIsWSL := True;
      Result := True;
      Exit;
    end;
  end;
end;

function OtherNativeProductInstalled: Boolean;
var
  Key: String;
begin
#ifdef ServerOnly
  Key := 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E23}_is1';
#else
  Key := 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E24}_is1';
#endif
  Result := RegKeyExists(HKCU, Key) or RegKeyExists(HKLM, Key);
end;

function InitializeSetup: Boolean;
var
  Answer: Integer;
begin
  Result := True;
  OtherPurgeData := False;
  if OtherNativeProductInstalled then
  begin
    MsgBox('flashcli-desktop and flashcli-server are mutually exclusive.' + CrLf +
      CrLf + 'Uninstall the other variant before installing this one.', mbError, MB_OK);
    Result := False;
    Exit;
  end;
  if FindOtherFlavor then
  begin
    Answer := MsgBox('A FlashServer for Windows + WSL installation is present.' + CrLf +
      CrLf + 'Uninstall it and install the native Windows version instead?', mbConfirmation, MB_YESNO);
    if Answer <> IDYES then
    begin
      Result := False;
      Exit;
    end;
    Answer := MsgBox('Also delete the previous installation''s data?' + CrLf + CrLf +
      'Yes: models, weights, runtimes, WSL distro, settings and logs.' + CrLf +
      'No: keep the data and remove only the old program.', mbConfirmation, MB_YESNO);
    OtherPurgeData := (Answer = IDYES);
  end;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  ResultCode: Integer;
  Args, OldSetup: String;
begin
  Result := '';
  NeedsRestart := False;
  if OtherUninstaller = '' then
    Exit;
  if not FileExists(OtherUninstaller) then
  begin
    OtherUninstaller := '';
    Exit;
  end;
  if OtherPurgeData and (OtherInstallDir <> '') then
  begin
    OldSetup := OtherInstallDir + '\payload\flashserver-setup.exe';
    if FileExists(OldSetup) then
      Exec(OldSetup, '--uninstall --backend wsl --purge-models --purge-settings --purge-distro --remove-cli',
        OtherInstallDir, SW_HIDE, ewWaitUntilTerminated, ResultCode);
  end;
  if not Exec(OtherUninstaller, '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART', OtherInstallDir,
      SW_HIDE, ewWaitUntilTerminated, ResultCode) then
    Result := 'Could not start the previous uninstaller: ' + OtherUninstaller
  else if ResultCode <> 0 then
    Result := 'The previous uninstaller exited with code ' + IntToStr(ResultCode);
end;

procedure RequestSetupCancel;
begin
  if ProgressCancelled then
    Exit;
  if not SaveStringToFile(CancelPath, 'cancel', False) then
    Exit;
  ProgressCancelled := True;
  ProgressCancelButton.Enabled := False;
  if ProgressPage <> nil then
    ProgressPage.Msg1Label.Caption := 'Cancellation requested.' + CrLf + CrLf +
      'Waiting for the setup engine to stop safely. The log remains available.';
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

function LastDoneCode(const Path: String): Integer;
var
  A: AnsiString;
  Lines: TStringList;
  I: Integer;
  Line: String;
begin
  Result := -1;
  if not LoadStringFromFile(Path, A) then
    Exit;
  Lines := TStringList.Create;
  try
    Lines.Text := String(A);
    for I := Lines.Count - 1 downto 0 do
    begin
      Line := Trim(Lines[I]);
      if Copy(Line, 1, 5) = 'DONE ' then
      begin
        Result := StrToIntDef(Copy(Line, 6, 8), -1);
        Exit;
      end;
    end;
  finally
    Lines.Free;
  end;
end;

procedure UpdateProgressFromFile(const Path: String; var Step, Total, Percent: Integer;
  var Caption: String);
var
  A: AnsiString;
  S, Line: String;
  Lines: TStringList;
  I, J: Integer;
begin
  if not LoadStringFromFile(Path, A) then
    Exit;
  S := String(A);
  Lines := TStringList.Create;
  try
    Lines.Text := S;
    for I := Lines.Count - 1 downto 0 do
    begin
      Line := Trim(Lines[I]);
      if Copy(Line, 1, 6) = 'PHASE ' then
      begin
        J := Pos(' ', Copy(Line, 7, Length(Line)));
        if J > 0 then
        begin
          Caption := Copy(Line, 7, J - 1);
          Percent := StrToIntDef(Copy(Line, 7 + J, 8), Percent);
          Step := Percent;
          Total := 100;
          Log('flashcli-progress step=' + IntToStr(Step) + '/100 done=0');
          Exit;
        end;
      end;
      if (Length(Line) > 3) and (Line[1] = '[') then
      begin
        J := Pos(']', Line);
        if J > 2 then
        begin
          Caption := Line;
          Log('flashcli-progress step=1/1 done=1');
          Exit;
        end;
      end;
    end;
  finally
    Lines.Free;
  end;
end;

function RunEnvironmentSetup: Boolean;
var
  ResultCode, Step, Total, Percent, Attempts: Integer;
  ProgressPath, DonePath, LogPath, Caption, Args: String;
  Started, HasDone, LastLogged: Boolean;
  LastStep, LastPercent: Integer;
begin
  Result := False;
  SetupError := '';
  SetupRunning := False;
  ProgressCancelled := False;
  ProgressPath := ExpandConstant('{tmp}\flashserver-progress-') +
    IntToStr(GetCurrentProcessId) + '.txt';
  DonePath := ProgressPath + '.done';
  CancelPath := ExpandConstant('{tmp}\flashcli-cancel-') +
    GetDateTimeString('yyyymmddhhnnss', #0, #0) + '-' +
    IntToStr(GetCurrentProcessId) + '.txt';
  LogPath := StateDir + '\logs\setup.log';
  DeleteFile(ProgressPath);
  DeleteFile(DonePath);
  DeleteFile(CancelPath);

  ProgressPage.Msg1Label.Caption := 'Installing the native Windows runtime...';
  ProgressPage.SetProgress(0, 100);
  ProgressPage.Show;
  ProgressPage.Msg2Label.Visible := False;
  ProgressCancelButton.Visible := True;
  ProgressCancelButton.Enabled := True;
  try
    Args := '--backend native --bin-dir "' + ExpandConstant('{app}\payload') +
      '" --prefix "' + ExpandConstant('{app}') + '" --agent' +
      ' --progress-file "' + ProgressPath + '" --cancel-file "' + CancelPath + '"';
    Started := Exec(ExpandConstant('{app}\payload\flashserver-setup.exe'), Args,
      ExpandConstant('{app}'), SW_HIDE, ewNoWait, ResultCode);
    if not Started then
      SetupError := 'Could not start flashserver-setup.exe.'
    else
    begin
      SetupRunning := True;
      Attempts := 0;
      Step := 0; Total := 100; Percent := 0;
      Caption := '';
      LastStep := -1; LastPercent := -1;
      LastLogged := False;
      while True do
      begin
        HasDone := FileExists(DonePath) or (LastDoneCode(ProgressPath) >= 0);
        if HasDone then
          Break;
        UpdateProgressFromFile(ProgressPath, Step, Total, Percent, Caption);
        if (Step <> LastStep) or (Percent <> LastPercent) or ((not LastLogged) and (Step > 0)) then
        begin
          ProgressPage.Msg1Label.Caption := 'Installing the native Windows runtime...' + CrLf +
            CrLf + Caption;
          ProgressPage.SetProgress(Step, 100);
          LastStep := Step; LastPercent := Percent;
          if Step > 0 then LastLogged := True;
        end;
        Sleep(200);
        Inc(Attempts);
      end;
      SetupRunning := False;
      if not ProgressCancelled then
      begin
        if FileExists(DonePath) then
          ResultCode := LastDoneCode(DonePath)
        else
          ResultCode := LastDoneCode(ProgressPath);
        if ResultCode = 0 then
        begin
          ProgressPage.Msg1Label.Caption := 'flashcli-desktop is ready' + CrLf + CrLf +
            'The native runtime is installed and the local API responded during setup.';
          ProgressPage.SetProgress(100, 100);
          Sleep(500);
          Result := True;
        end
        else
          SetupError := 'flashserver-setup.exe failed (exit code ' + IntToStr(ResultCode) + ').';
      end;
    end;
  finally
    ProgressCancelButton.Visible := False;
    ProgressPage.Hide;
    DeleteFile(ProgressPath);
    DeleteFile(DonePath);
    DeleteFile(CancelPath);
  end;
  if ProgressCancelled then
  begin
    MsgBox('Setup was cancelled.' + CrLf + CrLf + 'Review the log before running Setup again: ' + LogPath,
      mbInformation, MB_OK);
    Abort;
  end;
  if not Result then
  begin
    if SetupError = '' then
      SetupError := 'flashcli-desktop setup did not complete.';
    SetupError := SetupError + CrLf + CrLf + 'Review the full setup diagnostics at:' + CrLf + LogPath;
    MsgBox(SetupError, mbError, MB_OK);
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  ResultCode: Integer;
begin
  if CurStep = ssInstall then
  begin
#ifndef ServerOnly
    Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM flashcli-desktop.exe', '',
      SW_HIDE, ewWaitUntilTerminated, ResultCode);
#endif
  end;
  if CurStep = ssPostInstall then
    SetupOK := RunEnvironmentSetup;
end;

procedure InitializeWizard;
begin
  ProgressPage := CreateOutputProgressPage('Setting up {#ProductName}',
    'Installs the native Windows runtime for the current user.');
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
end;

function SetupReady: Boolean;
begin
  Result := SetupOK;
end;

procedure SyncUninstallOptions;
begin
  if CbAll.Checked then
  begin
    CbModels.Checked := True;
    CbCli.Checked := True;
    CbSettings.Checked := True;
  end;
end;

procedure SelectAllClick(Sender: TObject);
begin
  SyncUninstallOptions;
end;

procedure ShowUninstallOptions;
var
  Title: TNewStaticText;
  Btn: TButton;
begin
  UninstallForm := CreateCustomForm(540, 270, False, False);
  try
    UninstallForm.Caption := 'flashcli-desktop uninstall options';
    UninstallForm.Position := poScreenCenter;
    UninstallForm.BorderStyle := bsDialog;
    Title := TNewStaticText.Create(UninstallForm);
    Title.Parent := UninstallForm;
    Title.Left := ScaleX(16);
    Title.Top := ScaleY(14);
    Title.Width := ScaleX(508);
    Title.Caption := 'Keep model caches and settings by default. Select items to delete with the program.';
    CbAll := TCheckBox.Create(UninstallForm);
    CbAll.Parent := UninstallForm;
    CbAll.Left := ScaleX(16);
    CbAll.Top := ScaleY(46);
    CbAll.Width := ScaleX(508);
    CbAll.Caption := 'Select all (models, CLI, settings)';
    CbAll.Checked := False;
    CbAll.OnClick := @SelectAllClick;
    CbModels := TCheckBox.Create(UninstallForm);
    CbModels.Parent := UninstallForm;
    CbModels.Left := ScaleX(16);
    CbModels.Top := ScaleY(80);
    CbModels.Width := ScaleX(508);
    CbModels.Caption := 'Model caches, weights and runtimes (FLASHCLI_HOME, default ~/.flashcli)';
    CbModels.Checked := False;
    CbCli := TCheckBox.Create(UninstallForm);
    CbCli.Parent := UninstallForm;
    CbCli.Left := ScaleX(16);
    CbCli.Top := ScaleY(114);
    CbCli.Width := ScaleX(508);
    CbCli.Caption := 'flashcli command-line program';
    CbCli.Checked := False;
    CbSettings := TCheckBox.Create(UninstallForm);
    CbSettings.Parent := UninstallForm;
    CbSettings.Left := ScaleX(16);
    CbSettings.Top := ScaleY(148);
    CbSettings.Width := ScaleX(508);
    CbSettings.Caption := 'Client settings, API URL, logs and Agent state';
    CbSettings.Checked := False;
    Btn := TButton.Create(UninstallForm);
    Btn.Parent := UninstallForm;
    Btn.Caption := 'Uninstall';
    Btn.ModalResult := mrOk;
    Btn.Default := True;
    Btn.Left := ScaleX(408);
    Btn.Top := ScaleY(220);
    Btn.Width := ScaleX(116);
    Btn.Height := ScaleY(30);
    UninstallForm.ShowModal;
    PurgeModels := CbModels.Checked;
    RemoveCLI := CbCli.Checked;
    PurgeSettings := CbSettings.Checked;
  finally
    UninstallForm.Free;
  end;
end;

function InitializeUninstall: Boolean;
begin
  Result := True;
  PurgeModels := False;
  RemoveCLI := False;
  PurgeSettings := False;
  if UninstallSilent then
    Exit;
  ShowUninstallOptions;
end;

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
    Args := '--uninstall --backend native --prefix "' + ExpandConstant('{app}') + '"' +
      GetPurgeArgs('');
    if not Exec(ExpandConstant('{app}\payload\flashserver-setup.exe'), Args,
        ExpandConstant('{app}'), SW_HIDE, ewWaitUntilTerminated, ResultCode) then
      MsgBox('Could not start flashserver-setup.exe.', mbError, MB_OK)
    else if ResultCode <> 0 then
      MsgBox('flashserver-setup --uninstall exited with code ' +
        IntToStr(ResultCode) + '.' + CrLf + CrLf +
        'See ' + StateDir + '\logs\setup.log.', mbError, MB_OK);
  end;
end;

[CustomMessages]
WelcomeLabel2=This will install {#ProductName} for the current Windows user. The runtime is native Windows and does not use WSL.%n%nNo administrator privileges are required.
FinishedLabel={#ProductName} is installed and its native runtime has been started.%n%nDesktop and local applications use http://localhost:8790; API docs are at http://localhost:8790/docs.
