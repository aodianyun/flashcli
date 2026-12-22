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
Source: "{#PayloadDir}\flashserver-setup-windows-amd64.exe"; DestDir: "{tmp}"; DestName: "flashserver-setup-windows-amd64.exe"; Flags: dontcopy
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
  OtherFlavorPresent: Boolean;
  ConflictPage, DataPage: TInputOptionWizardPage;

function StateDir: String;
begin
  Result := ExpandConstant('{localappdata}') + '\flashcli-desktop';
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
    // The WSL flavor is installed per-machine with administrator rights, so
    // only the machine uninstall key is a trusted source. An HKCU entry is
    // user-writable and must never be elevated to remove the other flavor.
    if RegQueryStringValue(HKLM, Keys[I], 'UninstallString', UninstallString) then
    begin
      InstallLocation := '';
      RegQueryStringValue(HKLM, Keys[I], 'InstallLocation', InstallLocation);
      OtherUninstaller := RemoveQuotes(UninstallString);
      OtherInstallDir := TrimTrailingBackslash(InstallLocation);
      OtherIsWSL := True;
      Result := True;
      Exit;
    end;
  end;
end;

function OtherWSLFlavorInstalled: Boolean;
begin
  Result :=
    RegKeyExists(HKLM, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E21}_is1') or
    RegKeyExists(HKLM, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{D3F7A5E2-8C1B-4F6A-9E2D-7B4C1A9F3E22}_is1');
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
begin
  Result := True;
  OtherPurgeData := False;
  OtherFlavorPresent := False;
  if OtherNativeProductInstalled then
  begin
    MsgBox('flashcli-desktop and flashcli-server are mutually exclusive.' + CrLf +
      CrLf + 'Uninstall the other variant before installing this one.', mbError, MB_OK);
    Result := False;
    Exit;
  end;
  OtherFlavorPresent := FindOtherFlavor;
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
    Result := 'The previous WSL installation uninstaller could not be found. Uninstall it manually and retry.';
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
  I, J, K: Integer;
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
          { PHASE <name> <percent> <message>: parse just the numeric token, not
            a fixed 8-character slice that would include the message text. }
          S := Copy(Line, 7 + J, Length(Line));
          K := Pos(' ', S + ' ');
          Percent := StrToIntDef(Copy(S, 1, K - 1), Percent);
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

function TrimRight(const S: String): String;
var
  I: Integer;
begin
  I := Length(S);
  while (I > 0) and ((S[I] = ' ') or (S[I] = #9) or (S[I] = #13) or (S[I] = #10)) do
    Dec(I);
  Result := Copy(S, 1, I);
end;

{ Keep the progress/log view printable and bounded while showing the live tail. }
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

function ReadLogTail(const Path: String; MaxLines: Integer): String;
var
  A: AnsiString;
begin
  Result := '';
  if LoadStringFromFile(Path, A) then
    Result := ProgressTail(String(A), MaxLines);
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

procedure CleanupPreviousFlavor;
var
  ErrorCode, Step, Total, Percent, Attempts, CleanupCode: Integer;
  LogPath, ProgressPath, DonePath, Wrapper, Script, Args, Tail, DoneText, Title: String;
  CleanupHelper, InitialTail, CleanupDir, ExtractedHelper, DistroArg: String;
  A: AnsiString;
  Started: Boolean;
  LastTail: String;
begin
  if not OtherFlavorPresent then
    Exit;
  if (OtherUninstaller = '') or not FileExists(OtherUninstaller) then
  begin
    MsgBox('The previous WSL installation uninstaller could not be found. Uninstall it manually and retry.',
      mbError, MB_OK);
    Abort;
  end;
  LogPath := StateDir + '\logs\setup.log';
  // The elevated helper may run with the original user's token. Keep its
  // script, progress and completion marker in the user-writable state log
  // directory; Inno's protected {tmp} is not writable by that token.
  CleanupDir := StateDir + '\logs';
  ForceDirectories(CleanupDir);
  DonePath := CleanupDir + '\flashcli-old-uninstaller-' +
    IntToStr(GetCurrentProcessId) + '.done';
  Wrapper := CleanupDir + '\flashcli-run-old-uninstaller.ps1';
  ProgressPath := CleanupDir + '\flashcli-cleanup-progress-' +
    IntToStr(GetCurrentProcessId) + '.txt';
  CleanupHelper := CleanupDir + '\flashcli-cleanup-setup.exe';
  DistroArg := '';
  if LoadStringFromFile(StateDir + '\distro.txt', A) then
    if Trim(String(A)) <> '' then
      DistroArg := ' --distro "' + Trim(String(A)) + '"';
  InitialTail := ReadLogTail(LogPath, 10);
  DeleteFile(DonePath);
  DeleteFile(ProgressPath);
  DeleteFile(CleanupHelper);
  ProgressPage.Msg2Label.Visible := False;
  ProgressPage.ProgressBar.Style := npbstNormal;
  ProgressPage.SetProgress(1, 100);
  ProgressCancelButton.Visible := False;
  ProgressPage.Msg1Label.Caption :=
    'Removing previous Windows + WSL installation...' + CrLf + CrLf +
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
    // The WSL flavor is a machine install. A normal per-user launch needs one
    // UAC elevation for the helper; an already elevated test/installer context
    // must launch it directly instead of nesting another runas request.
    if IsAdmin then
      Started := Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
        Args, CleanupDir, SW_HIDE, ewNoWait, ErrorCode)
    else
      Started := ShellExec('runas', ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
        Args, CleanupDir, SW_HIDE, ewNoWait, ErrorCode);
    if not Started then
    begin
      MsgBox('Could not start the previous uninstaller helper: ' + SysErrorMessage(ErrorCode),
        mbError, MB_OK);
      Abort;
    end;
    Attempts := 0;
    LastTail := '';
    repeat
      Sleep(250);
      Inc(Attempts);
      Tail := ReadLogTail(LogPath, 10);
      if (InitialTail <> '') and (Tail = InitialTail) then
        Tail := 'Waiting for the previous uninstaller to write new log lines...';
      Percent := 5 + (Attempts div 2);
      if Percent > 45 then
        Percent := 45;
      if (Tail <> LastTail) or ((Attempts mod 4) = 0) then
      begin
        ProgressPage.Msg1Label.Caption :=
          'Removing previous Windows + WSL installation...' + CrLf +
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
      MsgBox('The previous uninstaller failed (exit code ' + IntToStr(CleanupCode) + ').' + CrLf + CrLf +
        ReadLogTail(LogPath, 12) + CrLf + 'Full log: ' + LogPath, mbError, MB_OK);
      Abort;
    end;
    if OtherWSLFlavorInstalled then
    begin
      MsgBox('The previous WSL uninstaller did not finish; uninstall it manually and retry.',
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
        'Removing previous installation data...' + CrLf + CrLf +
        'Stage 2 of 2: models, weights, runtimes, WSL distro, settings and CLI.' + CrLf +
        'Live log:';
      Args := '--uninstall --backend wsl --purge-models --purge-settings --purge-distro --remove-cli' +
        DistroArg + ' --progress-file "' + ProgressPath + '"';
      if IsAdmin then
        Started := Exec(CleanupHelper, Args, CleanupDir, SW_HIDE, ewNoWait, ErrorCode)
      else
        Started := ShellExec('runas', CleanupHelper, Args, CleanupDir,
          SW_HIDE, ewNoWait, ErrorCode);
      if not Started then
      begin
        MsgBox('Could not start the previous-data cleanup: ' + SysErrorMessage(ErrorCode),
          mbError, MB_OK);
        Abort;
      end;
      Attempts := 0;
      LastTail := '';
      Step := 0; Total := 100; Percent := 0;
      while LastDoneCode(ProgressPath) < 0 do
      begin
        UpdateProgressFromFile(ProgressPath, Step, Total, Percent, Title);
        Tail := ReadLogTail(ProgressPath, 10);
        ProgressPage.Msg1Label.Caption :=
          'Removing previous installation data... (' + IntToStr(50 + Percent div 2) + '%)' + CrLf +
          'Stage 2 of 2: models, weights, runtimes, WSL distro, settings and CLI.' + CrLf + CrLf + Tail;
        ProgressPage.SetProgress(50 + Percent div 2, 100);
        Sleep(250);
        Inc(Attempts);
        if Attempts > 7200 then
        begin
          MsgBox('The previous-data cleanup did not finish within 30 minutes. Review ' + LogPath,
            mbError, MB_OK);
          Abort;
        end;
      end;
      CleanupCode := LastDoneCode(ProgressPath);
      DeleteFile(ProgressPath);
      DeleteFile(ProgressPath + '.done');
      if CleanupCode <> 0 then
      begin
        MsgBox('The previous-data cleanup failed (exit code ' + IntToStr(CleanupCode) + ').' + CrLf +
          CrLf + ReadLogTail(LogPath, 12) + CrLf + 'Full log: ' + LogPath, mbError, MB_OK);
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
    if OtherFlavorPresent then
      CleanupPreviousFlavor;
#ifndef ServerOnly
    Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM flashcli-desktop.exe', '',
      SW_HIDE, ewWaitUntilTerminated, ResultCode);
#endif
  end;
  if CurStep = ssPostInstall then
  begin
    SetupOK := RunEnvironmentSetup;
    if not SetupOK then
      Abort;
  end;
end;

procedure InitializeWizard;
begin
  if OtherFlavorPresent then
  begin
    ConflictPage := CreateInputOptionPage(wpWelcome,
      'Existing Windows + WSL FlashServer installation',
      'A FlashServer for Windows + WSL installation is present.' + CrLf +
      'Uninstall it and install the native Windows version instead?',
      'Choose how to continue, then click Next.', True, False);
    ConflictPage.Add('Uninstall the Windows + WSL installation and install the native Windows version');
    ConflictPage.Add('Keep the existing Windows + WSL installation and exit Setup (click Cancel)');
    ConflictPage.SelectedValueIndex := 0;

    DataPage := CreateInputOptionPage(ConflictPage.ID,
      'Previous installation data',
      'Also delete the previous installation''s data?',
      'Choose whether to remove data while uninstalling the old program.', True, False);
    DataPage.Add('Yes: also delete models, weights, runtimes, WSL distro, settings and logs');
    DataPage.Add('No: keep the data and remove only the old program');
    DataPage.SelectedValueIndex := 0;
  end;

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
  LayoutProgressPage;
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
    CbSettings.Caption := 'Remaining client settings and UI state (logs preserved)';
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
