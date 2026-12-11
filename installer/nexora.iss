#ifndef MyAppVersion
  #define MyAppVersion "1.3.0"
#endif
#ifndef ChromeStoreExtID
  #define ChromeStoreExtID "acndbinkfmakejpabikfkhhbmmbbicii"
#endif
#ifndef EdgeStoreExtID
  #define EdgeStoreExtID "odpeamgoacnacdcoejdfdecohgjpmafm"
#endif

[Setup]
AppId={{8D6D47F9-7E7E-4D6D-9B26-4E91E2A7C100}
AppName=Nexora Download Manager
AppVersion={#MyAppVersion}
AppVerName=Nexora Download Manager {#MyAppVersion}
AppPublisher=Nexora Open Source
AppPublisherURL=https://github.com/DilshanLahiruKumara/Nexora
AppSupportURL=https://github.com/DilshanLahiruKumara/Nexora/issues
AppUpdatesURL=https://github.com/DilshanLahiruKumara/Nexora/releases
DefaultDirName={localappdata}\Programs\Nexora
DefaultGroupName=Nexora Download Manager
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
DisableProgramGroupPage=yes
LicenseFile=..\LICENSE
SetupIconFile=..\assets\nexora.ico
UninstallDisplayIcon={app}\nexora-gui.exe
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
OutputDir=..\release
OutputBaseFilename=Nexora-Setup-v{#MyAppVersion}-windows-amd64
ChangesEnvironment=yes
CloseApplications=force
RestartApplications=yes

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"
Name: "addtopath"; Description: "Add Nexora CLI (`nexora.exe`) to your user PATH"; GroupDescription: "System Integration:"
Name: "runonstartup"; Description: "Start Nexora background daemon automatically when Windows starts"; GroupDescription: "System Integration:"; Flags: unchecked

[Files]
Source: "..\bin\nexora.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\bin\nexora-gui.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\README.md"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\LICENSE"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\Nexora Download Manager"; Filename: "{app}\nexora-gui.exe"; IconFilename: "{app}\nexora-gui.exe"
Name: "{group}\{cm:UninstallProgram,Nexora Download Manager}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\Nexora Download Manager"; Filename: "{app}\nexora-gui.exe"; IconFilename: "{app}\nexora-gui.exe"; Tasks: desktopicon

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Nexora"; ValueData: """{app}\nexora.exe"" daemon"; Flags: uninsdeletevalue; Tasks: runonstartup
#if ChromeStoreExtID != ""
Root: HKCU; Subkey: "Software\Google\Chrome\Extensions\{#ChromeStoreExtID}"; ValueType: string; ValueName: "update_url"; ValueData: "https://clients2.google.com/service/update2/crx"; Flags: uninsdeletekey
Root: HKCU; Subkey: "Software\BraveSoftware\Brave-Browser\Extensions\{#ChromeStoreExtID}"; ValueType: string; ValueName: "update_url"; ValueData: "https://clients2.google.com/service/update2/crx"; Flags: uninsdeletekey
#endif
#if EdgeStoreExtID != ""
Root: HKCU; Subkey: "Software\Microsoft\Edge\Extensions\{#EdgeStoreExtID}"; ValueType: string; ValueName: "update_url"; ValueData: "https://edge.microsoft.com/extensionwebstorebase/v1/crx"; Flags: uninsdeletekey
#endif

[Run]
Filename: "{app}\nexora.exe"; Parameters: "install-native-host --auto"; Flags: runhidden waituntilterminated
Filename: "{app}\nexora-gui.exe"; Description: "Launch Nexora Download Manager"; Flags: nowait postinstall

[UninstallRun]
Filename: "{app}\nexora.exe"; Parameters: "uninstall-native-host"; Flags: runhidden skipifdoesntexist; RunOnceId: "UninstallNexoraNativeHost"

[Code]
const
  EnvSubKey = 'Environment';

procedure StopRunningNexora();
var
  Res: Integer;
begin
  Exec('taskkill.exe', '/F /IM nexora-gui.exe', '', SW_HIDE, ewWaitUntilTerminated, Res);
  Exec('taskkill.exe', '/F /IM nexora.exe', '', SW_HIDE, ewWaitUntilTerminated, Res);
  Sleep(250);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  StopRunningNexora();
  Result := '';
end;

procedure AddDirToUserPath(DirToAdd: string);
var
  CurPath: string;
begin
  if not RegQueryStringValue(HKCU, EnvSubKey, 'Path', CurPath) then
    CurPath := '';
  if Pos(';' + Uppercase(DirToAdd) + ';', ';' + Uppercase(CurPath) + ';') > 0 then
    Exit;
  if (CurPath <> '') and (CurPath[Length(CurPath)] <> ';') then
    CurPath := CurPath + ';';
  CurPath := CurPath + DirToAdd;
  RegWriteExpandStringValue(HKCU, EnvSubKey, 'Path', CurPath);
end;

procedure RemoveDirFromUserPath(DirToRemove: string);
var
  CurPath, UpperCur, Target, Updated: string;
  P: Integer;
begin
  if not RegQueryStringValue(HKCU, EnvSubKey, 'Path', CurPath) then
    Exit;
  UpperCur := ';' + Uppercase(CurPath) + ';';
  Target := ';' + Uppercase(DirToRemove) + ';';
  P := Pos(Target, UpperCur);
  if P = 0 then
    Exit;
  Updated := Copy(';' + CurPath + ';', 1, P - 1) + ';' + Copy(';' + CurPath + ';', P + Length(Target), Length(CurPath) + 2);
  while Pos(';;', Updated) > 0 do
    StringChangeEx(Updated, ';;', ';', True);
  if (Length(Updated) > 0) and (Updated[1] = ';') then
    Delete(Updated, 1, 1);
  if (Length(Updated) > 0) and (Updated[Length(Updated)] = ';') then
    Delete(Updated, Length(Updated), 1);
  RegWriteExpandStringValue(HKCU, EnvSubKey, 'Path', Updated);
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if (CurStep = ssPostInstall) and WizardIsTaskSelected('addtopath') then
    AddDirToUserPath(ExpandConstant('{app}'));
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usUninstall then
    StopRunningNexora();
  if CurUninstallStep = usPostUninstall then
    RemoveDirFromUserPath(ExpandConstant('{app}'));
end;
