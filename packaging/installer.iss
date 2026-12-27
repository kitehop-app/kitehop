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
Source: "payload\web\dist\*"; DestDir: "{app}\web\dist"; Flags: ignoreversion recursesubdirs

[Icons]
Name: "{userprograms}\KiteHop"; Filename: "{app}\kitehop-desktop.exe"; IconFilename: "{app}\KiteHop.ico"
