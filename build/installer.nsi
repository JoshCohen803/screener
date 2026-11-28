; Screener installer (NSIS). Built by build/build.sh.
Unicode true
!ifndef VERSION
  !define VERSION "0.0.0"
!endif
!define APPNAME "Screener"
!define SVC "Screener"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Screener"
; The earlier test builds (0.1.x) used these names. The installer removes them.
!define OLDSVC "PointScreener"
!define OLDKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\PointScreener"

Name "${APPNAME}"
OutFile "out\Screener-Setup-${VERSION}.exe"
InstallDir "$PROGRAMFILES64\Screener"
RequestExecutionLevel admin
SetCompressor /SOLID lzma
BrandingText "Screener ${VERSION}"
VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "Screener"
VIAddVersionKey "FileDescription" "Screener installer"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "FreeSWITCH is MPL 1.1"

!include "MUI2.nsh"
!include "x64.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

!define MUI_ICON "..\winres\icon.ico"
!define MUI_UNICON "..\winres\icon.ico"
!define MUI_WELCOMEPAGE_TITLE "Install Screener ${VERSION}"
!define MUI_WELCOMEPAGE_TEXT "This installs Screener and its phone engine (FreeSWITCH) on this PC.$\r$\n$\r$\nA new install starts with phones off, so other phone software on this PC keeps its lines until you turn phones on.$\r$\n$\r$\nIf an earlier test build (Point Screener 0.1.x) is on this PC, it is removed completely first, including its settings and logs.$\r$\n$\r$\nIf Screener is already installed, its settings are kept (a backup copy is saved first). Calls on Screener's lines are cut off during the update.$\r$\n$\r$\nClick Next to continue."
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_TITLE "Screener is installed"
!define MUI_FINISHPAGE_TEXT "Desktop shortcuts:$\r$\n  Screener$\r$\n  Screener - Phones on / Screener - Phones off$\r$\n  Uninstall Screener (everything)$\r$\n$\r$\nPhones are off until you turn them on."
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "Open Screener"
!define MUI_FINISHPAGE_RUN_FUNCTION OpenScreen
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_ICONSTOP "Screener needs 64-bit Windows 10 or newer."
    Abort
  ${EndIf}
  SetRegView 64
FunctionEnd

Function un.onInit
  SetRegView 64
  MessageBox MB_YESNO|MB_ICONEXCLAMATION "Uninstall Screener completely?$\r$\n$\r$\nThis stops it and removes the program, its phone engine, all its settings, logs and test recordings, its firewall rules and its shortcuts.$\r$\n$\r$\nTo keep the call logs, click No and copy C:\ProgramData\Screener\logs somewhere first." IDYES +2
  Abort
FunctionEnd

Function OpenScreen
  ; Opens as the signed-in user (not as administrator).
  Exec '"$WINDIR\explorer.exe" "$DESKTOP\Screener.lnk"'
FunctionEnd

!macro StopService
  DetailPrint "Stopping Screener (if running)..."
  nsExec::ExecToLog 'net stop ${SVC}'
  Pop $0
  Sleep 1500
  nsExec::ExecToLog 'taskkill /F /IM FreeSwitchConsole.exe'
  Pop $0
  nsExec::ExecToLog 'taskkill /F /IM ScreenerWindow.exe'
  Pop $0
  Sleep 500
!macroend

; Removes the 0.1.x test build ("Point Screener"). Its settings and engine log held plain-text
; SIP passwords, so its data folder is deleted, not migrated.
!macro RemoveOldBuild
  nsExec::ExecToLog 'sc query ${OLDSVC}'
  Pop $0
  ${If} $0 == 0
  ${OrIf} ${FileExists} "$PROGRAMFILES64\Point Screener\*.*"
  ${OrIf} ${FileExists} "$APPDATA\PointScreener\*.*"
    DetailPrint "Removing the earlier test build (Point Screener)..."
    nsExec::ExecToLog 'net stop ${OLDSVC}'
    Pop $0
    Sleep 1500
    nsExec::ExecToLog 'taskkill /F /IM PointScreener.exe'
    Pop $0
    nsExec::ExecToLog 'taskkill /F /IM FreeSwitchConsole.exe'
    Pop $0
    Sleep 500
    nsExec::ExecToLog 'sc delete ${OLDSVC}'
    Pop $0
    nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="Point Screener phone engine"'
    Pop $0
    nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="Point Screener screen"'
    Pop $0
    Delete "$DESKTOP\Point Screener.lnk"
    Delete "$DESKTOP\Switch to Phonebox.lnk"
    Delete "$DESKTOP\Switch to Point Screener.lnk"
    Delete "$DESKTOP\Uninstall Point Screener (everything).lnk"
    RMDir /r "$SMPROGRAMS\Point Screener"
    RMDir /r "$APPDATA\PointScreener"
    RMDir /r "$PROGRAMFILES64\Point Screener"
    DeleteRegKey HKLM "${OLDKEY}"
  ${EndIf}
!macroend

Section "Install"
  SetShellVarContext all
  !insertmacro RemoveOldBuild
  !insertmacro StopService

  ; Back up existing settings before anything changes (logins in it are encrypted).
  ${If} ${FileExists} "$APPDATA\Screener\settings.json"
    ${GetTime} "" "L" $0 $1 $2 $3 $4 $5 $6
    CreateDirectory "$APPDATA\Screener\backups"
    CopyFiles /SILENT "$APPDATA\Screener\settings.json" "$APPDATA\Screener\backups\settings-$2$1$0-$4$5$6-before-${VERSION}.json"
    DetailPrint "Settings backed up to $APPDATA\Screener\backups"
  ${EndIf}

  SetOutPath "$INSTDIR"
  File "stage\Screener.exe"
  File "stage\README.txt"
  SetOutPath "$INSTDIR\licenses"
  File /r "stage\licenses\*.*"
  SetOutPath "$INSTDIR\engine"
  File /r "stage\engine\*.*"
  SetOutPath "$INSTDIR"

  ; Data folder: readable only by Windows itself and administrators (logs readable by users).
  CreateDirectory "$APPDATA\Screener"
  CreateDirectory "$APPDATA\Screener\logs"
  CreateDirectory "$APPDATA\Screener\public"
  nsExec::ExecToLog 'icacls "$APPDATA\Screener" /inheritance:r /grant:r *S-1-5-18:(OI)(CI)F *S-1-5-32-544:(OI)(CI)F /grant *S-1-5-32-545:(RX)'
  Pop $0
  nsExec::ExecToLog 'icacls "$APPDATA\Screener\logs" /grant *S-1-5-32-545:(OI)(CI)RX'
  Pop $0
  nsExec::ExecToLog 'icacls "$APPDATA\Screener\public" /grant *S-1-5-32-545:(OI)(CI)RX'
  Pop $0

  ; Windows service (starts with Windows, restarts itself if it ever stops).
  nsExec::ExecToLog 'sc query ${SVC}'
  Pop $0
  ${If} $0 == 0
    nsExec::ExecToLog 'sc config ${SVC} binPath= "\"$INSTDIR\Screener.exe\" service" start= auto'
  ${Else}
    nsExec::ExecToLog 'sc create ${SVC} binPath= "\"$INSTDIR\Screener.exe\" service" start= auto DisplayName= "Screener"'
  ${EndIf}
  Pop $0
  nsExec::ExecToLog 'sc description ${SVC} "Screener call screener and phone system"'
  Pop $0
  nsExec::ExecToLog 'sc failure ${SVC} reset= 86400 actions= restart/5000/restart/10000/restart/30000'
  Pop $0

  ; Firewall: phone engine (SIP and call audio). The screen's own port rule is added by the service.
  nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="Screener phone engine"'
  Pop $0
  nsExec::ExecToLog 'netsh advfirewall firewall add rule name="Screener phone engine" dir=in action=allow program="$INSTDIR\engine\FreeSwitchConsole.exe" enable=yes profile=any'
  Pop $0

  ; Shortcuts for everyone on this PC.
  CreateShortCut "$DESKTOP\Screener.lnk" "$INSTDIR\Screener.exe" "open" "$INSTDIR\Screener.exe" 0
  CreateShortCut "$DESKTOP\Screener - Phones on.lnk" "$INSTDIR\Screener.exe" "phones-on" "$INSTDIR\Screener.exe" 0
  CreateShortCut "$DESKTOP\Screener - Phones off.lnk" "$INSTDIR\Screener.exe" "phones-off" "$INSTDIR\Screener.exe" 0
  CreateShortCut "$DESKTOP\Uninstall Screener (everything).lnk" "$INSTDIR\Uninstall.exe"
  CreateDirectory "$SMPROGRAMS\Screener"
  CreateShortCut "$SMPROGRAMS\Screener\Screener.lnk" "$INSTDIR\Screener.exe" "open" "$INSTDIR\Screener.exe" 0
  CreateShortCut "$SMPROGRAMS\Screener\Screener - Phones on.lnk" "$INSTDIR\Screener.exe" "phones-on" "$INSTDIR\Screener.exe" 0
  CreateShortCut "$SMPROGRAMS\Screener\Screener - Phones off.lnk" "$INSTDIR\Screener.exe" "phones-off" "$INSTDIR\Screener.exe" 0
  CreateShortCut "$SMPROGRAMS\Screener\Log files.lnk" "$APPDATA\Screener\logs"
  CreateShortCut "$SMPROGRAMS\Screener\Uninstall Screener (everything).lnk" "$INSTDIR\Uninstall.exe"

  WriteUninstaller "$INSTDIR\Uninstall.exe"
  WriteRegStr HKLM "${UNKEY}" "DisplayName" "Screener"
  WriteRegStr HKLM "${UNKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${UNKEY}" "DisplayIcon" "$INSTDIR\Screener.exe"
  WriteRegStr HKLM "${UNKEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKLM "${UNKEY}" "InstallLocation" "$INSTDIR"
  WriteRegDWORD HKLM "${UNKEY}" "NoModify" 1
  WriteRegDWORD HKLM "${UNKEY}" "NoRepair" 1

  DetailPrint "Starting Screener..."
  nsExec::ExecToLog 'net start ${SVC}'
  Pop $0
SectionEnd

Section "Uninstall"
  SetShellVarContext all
  !insertmacro StopService
  nsExec::ExecToLog 'sc delete ${SVC}'
  Pop $0
  nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="Screener phone engine"'
  Pop $0
  nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="Screener screen"'
  Pop $0
  Delete "$DESKTOP\Screener.lnk"
  Delete "$DESKTOP\Screener - Phones on.lnk"
  Delete "$DESKTOP\Screener - Phones off.lnk"
  Delete "$DESKTOP\Uninstall Screener (everything).lnk"
  RMDir /r "$SMPROGRAMS\Screener"
  RMDir /r "$APPDATA\Screener"
  RMDir /r "$INSTDIR"
  ; The window keeper and Screener's own browser profile (docked mode), for this Windows user.
  SetShellVarContext current
  RMDir /r "$LOCALAPPDATA\Screener"
  SetShellVarContext all
  DeleteRegKey HKLM "${UNKEY}"
  MessageBox MB_ICONINFORMATION "Screener has been removed."
SectionEnd
