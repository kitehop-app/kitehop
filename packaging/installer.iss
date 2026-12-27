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

[InstallDelete]
Type: files; Name: "{app}\web\dist\assets\index-*.js"; Check: ExistingInstall
Type: files; Name: "{app}\web\dist\assets\index-*.css"; Check: ExistingInstall

[Files]
Source: "payload\kitehop.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\kitehop-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\KiteHop.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\LICENSE"; DestDir: "{app}"; Flags: ignoreversion
Source: "payload\web\dist\*"; DestDir: "{app}\web\dist"; Flags: ignoreversion recursesubdirs

[Icons]
Name: "{userprograms}\KiteHop"; Filename: "{app}\kitehop-desktop.exe"; IconFilename: "{app}\KiteHop.ico"

[Code]
function ExistingInstall: Boolean;
begin
  Result := FileExists(ExpandConstant('{app}\kitehop-desktop.exe')) and
            FileExists(ExpandConstant('{app}\kitehop.exe'));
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
end;

function InitializeUninstall: Boolean;
var
  Problem: String;
begin
  Problem := CheckPrograms;
  Result := Problem = '';
  if not Result then SuppressibleMsgBox(Problem, mbError, MB_OK, IDOK);
end;
