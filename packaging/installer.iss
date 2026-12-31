[Setup]
AppId=app.kitehop.desktop
AppName=KiteHop
AppVersion=@VERSION@
AppPublisher=KiteHop
DefaultDirName={localappdata}\Programs\KiteHop
DisableDirPage=yes
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=@ARCH@
ArchitecturesInstallIn64BitMode=@ARCH@
; Wails derives this mutex from the desktop single-instance ID.
AppMutex=wails-app-app.kitehop.desktop-sim
OutputDir=.
OutputBaseFilename=@NAME@
SetupIconFile=payload\KiteHop.ico
UninstallDisplayIcon={app}\KiteHop.ico
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
CloseApplications=yes
RestartApplications=no

[Files]
Source: "payload\kitehop.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\kitehop-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\KiteHop.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\LICENSE"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\THIRD-PARTY-NOTICES.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\web\dist\*"; DestDir: "{app}\web\dist"; Flags: ignoreversion recursesubdirs
; Preserve the previous receipt if copying the new web files is interrupted.
Source: "payload\kitehop-assets.txt"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{userprograms}\KiteHop"; Filename: "{app}\kitehop-desktop.exe"; IconFilename: "{app}\KiteHop.ico"

[Code]
var
  PriorAssets: TArrayOfString;

function AssetAttributes(Path: String): Cardinal;
  external 'GetFileAttributesW@kernel32.dll stdcall';

function SafeTree: Boolean;
begin
  { Never clean up files through a junction or a symbolic link. }
  Result := ((AssetAttributes(ExpandConstant('{app}')) and $400) = 0) and
            ((AssetAttributes(ExpandConstant('{app}\web')) and $400) = 0) and
            ((AssetAttributes(ExpandConstant('{app}\web\dist')) and $400) = 0) and
            ((AssetAttributes(ExpandConstant('{app}\web\dist\assets')) and $400) = 0) and
            ((AssetAttributes(ExpandConstant('{app}\kitehop-assets.txt')) and $400) = 0);
end;

procedure RegisterPreviousData(PreviousDataKey: Integer);
begin
  SetPreviousData(PreviousDataKey, 'WebAssetReceipt', '@RECEIPT@');
end;

function ReadReceipt(Expected: String; var Lines: TArrayOfString): Boolean;
var
  Receipt: String;
begin
  Result := False;
  if (Expected = '') or not SafeTree then Exit;
  Receipt := ExpandConstant('{app}\kitehop-assets.txt');
  try
    if CompareText(GetSHA256OfFile(Receipt), Expected) = 0 then
      Result := LoadStringsFromFile(Receipt, Lines);
  except
    Log('Skipping unavailable web asset receipt.');
  end;
end;

function AssetName(Line: String): String;
var
  I: Integer;
  Name, Stem: String;
begin
  Result := '';
  if (Length(Line) < 67) or (Length(Line) > 305) then Exit;
  if Line[65] <> ' ' then Exit;
  Name := Copy(Line, 66, Length(Line));
  if (Name[1] = '.') or (Name[Length(Name)] = '.') then Exit;
  for I := 1 to Length(Name) do
    if Pos(Name[I], 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-') = 0 then Exit;
  Stem := Copy(Name, 1, Pos('.', Name) - 1);
  if (Stem = '') or (CompareText(Stem, 'CON') = 0) or (CompareText(Stem, 'PRN') = 0) or
     (CompareText(Stem, 'NUL') = 0) or (CompareText(Stem, 'AUX') = 0) then Exit;
  if (Length(Stem) = 4) and (Pos(Copy(Stem, 4, 1), '123456789') > 0) and
     ((CompareText(Copy(Stem, 1, 3), 'COM') = 0) or
      (CompareText(Copy(Stem, 1, 3), 'LPT') = 0)) then Exit;
  Result := Name;
end;

function IsCurrent(Name: String; const Installed: TArrayOfString): Boolean;
var
  I: Integer;
begin
  Result := True;
  for I := 0 to GetArrayLength(Installed) - 1 do
    if CompareText(Name, AssetName(Installed[I])) = 0 then Exit;
  Result := False;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Installed: TArrayOfString;
  I: Integer;
  Name, Path: String;
begin
  if (CurStep <> ssPostInstall) or (GetArrayLength(PriorAssets) = 0) then Exit;
  if not ReadReceipt('@RECEIPT@', Installed) then Exit;
  for I := 0 to GetArrayLength(PriorAssets) - 1 do begin
    Name := AssetName(PriorAssets[I]);
    if (Name <> '') and not IsCurrent(Name, Installed) then begin
      Path := ExpandConstant('{app}\web\dist\assets\') + Name;
      try
        if ((AssetAttributes(Path) and $410) = 0) and
           (CompareText(GetSHA256OfFile(Path), Copy(PriorAssets[I], 1, 64)) = 0) then
          DeleteFile(Path);
      except
        Log('Keeping an unreadable web asset.');
      end;
    end;
  end;
end;

function CanReplace(const Path: String): Boolean;
var
  Stream: TFileStream;
begin
  Result := True;
  if not FileExists(Path) then Exit;
  try
    { Open an existing file for exclusive read/write access without altering it. }
    Stream := TFileStream.Create(Path, $0012);
    Stream.Free;
  except
    Result := False;
  end;
end;

function CheckPrograms: String;
begin
  Result := '';
  if not CanReplace(ExpandConstant('{app}\kitehop-desktop.exe')) or
     not CanReplace(ExpandConstant('{app}\kitehop.exe')) then
    Result := 'Quit KiteHop from the tray and run "kitehop.exe stop" in the installation folder. Then try again.';
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := CheckPrograms;
  SetArrayLength(PriorAssets, 0);
  if (Result = '') and FileExists(ExpandConstant('{app}\kitehop-desktop.exe')) and
      FileExists(ExpandConstant('{app}\kitehop.exe')) then
    if not ReadReceipt(GetPreviousData('WebAssetReceipt', ''), PriorAssets) then
      SetArrayLength(PriorAssets, 0);
end;

function InitializeUninstall: Boolean;
var
  Problem: String;
begin
  Problem := CheckPrograms;
  Result := Problem = '';
  if not Result then SuppressibleMsgBox(Problem, mbError, MB_OK, IDOK);
end;
