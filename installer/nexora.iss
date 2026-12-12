#ifndef MyAppVersion
  #define MyAppVersion "1.4.0"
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
CloseApplications=no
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

function StopRunningNexora(): Boolean;
var
  Res: Integer;
  ScriptPath, ScriptText, Params: String;
begin
  ScriptPath := ExpandConstant('{tmp}\nexora-stop-installed.ps1');
  ScriptText :=
    'param([string]$InstallDir)' + #13#10 +
    '$ErrorActionPreference = "Stop"' + #13#10 +
    '$targets = @([IO.Path]::GetFullPath((Join-Path $InstallDir "nexora.exe")), [IO.Path]::GetFullPath((Join-Path $InstallDir "nexora-gui.exe")))' + #13#10 +
    'function installed { Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and ($targets -contains $_.ExecutablePath) } }' + #13#10 +
    '$infoPath = Join-Path $env:LOCALAPPDATA "Nexora\daemon.json"' + #13#10 +
    'if (Test-Path -LiteralPath $infoPath) {' + #13#10 +
    '  try { $info = Get-Content -LiteralPath $infoPath -Raw | ConvertFrom-Json; $proc = installed | Where-Object { $_.ProcessId -eq $info.pid -and $_.ExecutablePath -ieq $targets[0] }; if ($proc) { Invoke-RestMethod -Method Post -Uri ("http://127.0.0.1:{0}/api/v1/shutdown" -f [int]$info.port) -Headers @{ Authorization = "Bearer " + $info.token } -TimeoutSec 3 | Out-Null } } catch { }' + #13#10 +
    '}' + #13#10 +
    '$until = (Get-Date).AddSeconds(8); do { $remaining = @(installed); if ($remaining.Count -eq 0) { exit 0 }; Start-Sleep -Milliseconds 200 } while ((Get-Date) -lt $until)' + #13#10 +
    'foreach ($p in $remaining) { $current = Get-CimInstance Win32_Process -Filter ("ProcessId=" + $p.ProcessId); if ($current -and $current.ExecutablePath -and ($targets -contains $current.ExecutablePath)) { Stop-Process -Id $p.ProcessId -Force -ErrorAction Stop } }' + #13#10 +
    'Start-Sleep -Milliseconds 500; if (@(installed).Count -ne 0) { exit 1 }; exit 0';
  Result := False;
  if not SaveStringToFile(ScriptPath, ScriptText, False) then Exit;
  Params := '-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "' + ScriptPath + '" "' + ExpandConstant('{app}') + '"';
  if Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'), Params, '', SW_HIDE, ewWaitUntilTerminated, Res) then
    Result := Res = 0;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  if StopRunningNexora() then Result := ''
  else Result := 'Unable to stop the installed Nexora processes. Close Nexora and try again.';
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
    if not StopRunningNexora() then MsgBox('Unable to stop the installed Nexora processes. Close Nexora before uninstalling.', mbError, MB_OK);
  if CurUninstallStep = usPostUninstall then
    RemoveDirFromUserPath(ExpandConstant('{app}'));
end;
