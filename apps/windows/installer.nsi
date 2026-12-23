; installer.nsi builds Vandra's Windows installer: for the person who runs
; it, with no administrator, into their own programs folder. Updates later
; come from the app itself. scripts/build-windows.sh passes VERSION, ARCH,
; SRC (the app's folder), ICON and OUT.

Unicode true
SetCompressor /SOLID lzma
RequestExecutionLevel user
ManifestDPIAware true

Name "Vandra"
OutFile "${OUT}"
InstallDir "$LOCALAPPDATA\Programs\Vandra"
Icon "${ICON}"
UninstallIcon "${ICON}"
BrandingText " "
ShowInstDetails nevershow
ShowUninstDetails nevershow

!include "MUI2.nsh"
!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_FINISHPAGE_RUN "$INSTDIR\Vandra.exe"
!define MUI_FINISHPAGE_RUN_TEXT "Open Vandra"
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
; What the Node keeps stays for a later install to take up; say so.
!define MUI_UNCONFIRMPAGE_TEXT_TOP "Your conversations, identity and settings stay on this PC, in:$\r$\n$APPDATA\vandra$\r$\n$LOCALAPPDATA\Vandra"
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

VIProductVersion "${VERSION}.0"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductName" "Vandra"
VIAddVersionKey /LANG=${LANG_ENGLISH} "LegalCopyright" "Vandra"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileDescription" "Vandra Setup"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductVersion" "${VERSION}"

!define UNINSTALL "Software\Microsoft\Windows\CurrentVersion\Uninstall\Vandra"

Section
  ; A running app keeps its files; they are moved aside, and the app,
  ; finding itself replaced, starts the new one. The next start removes them.
  Delete "$INSTDIR\Vandra.exe.old"
  Delete "$INSTDIR\bin\vandra.exe.old"
  IfFileExists "$INSTDIR\Vandra.exe" 0 +2
    Rename "$INSTDIR\Vandra.exe" "$INSTDIR\Vandra.exe.old"
  IfFileExists "$INSTDIR\bin\vandra.exe" 0 +2
    Rename "$INSTDIR\bin\vandra.exe" "$INSTDIR\bin\vandra.exe.old"
  RMDir /r "$INSTDIR\web"

  SetOutPath "$INSTDIR"
  File "${SRC}\Vandra.exe"
  SetOutPath "$INSTDIR\bin"
  File "${SRC}\bin\vandra.exe"
  SetOutPath "$INSTDIR\web"
  File /r "${SRC}\web\*"
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  CreateShortcut "$SMPROGRAMS\Vandra.lnk" "$INSTDIR\Vandra.exe"

  ; vandra:// links, as a relay's page offers, open in the app.
  WriteRegStr HKCU "Software\Classes\vandra" "" "URL:Vandra"
  WriteRegStr HKCU "Software\Classes\vandra" "URL Protocol" ""
  WriteRegStr HKCU "Software\Classes\vandra\DefaultIcon" "" "$INSTDIR\Vandra.exe,0"
  WriteRegStr HKCU "Software\Classes\vandra\shell\open\command" "" '"$INSTDIR\Vandra.exe" "%1"'

  WriteRegStr HKCU "${UNINSTALL}" "DisplayName" "Vandra"
  WriteRegStr HKCU "${UNINSTALL}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL}" "Publisher" "Vandra"
  WriteRegStr HKCU "${UNINSTALL}" "DisplayIcon" "$INSTDIR\Vandra.exe"
  WriteRegStr HKCU "${UNINSTALL}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  ; The app stops its Node, as Quit in its menu does, before its files go.
  IfFileExists "$INSTDIR\Vandra.exe" 0 +2
    ExecWait '"$INSTDIR\Vandra.exe" --quit'

  Delete "$SMPROGRAMS\Vandra.lnk"
  DeleteRegKey HKCU "Software\Classes\vandra"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "Vandra"
  DeleteRegKey HKCU "Software\Vandra"
  DeleteRegKey HKCU "${UNINSTALL}"

  Delete /REBOOTOK "$INSTDIR\Vandra.exe"
  Delete /REBOOTOK "$INSTDIR\Vandra.exe.old"
  Delete /REBOOTOK "$INSTDIR\bin\vandra.exe"
  Delete /REBOOTOK "$INSTDIR\bin\vandra.exe.old"
  RMDir "$INSTDIR\bin"
  RMDir /r "$INSTDIR\web"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  ; What the Node keeps (conversations, its identity, devices) stays, as
  ; on a Mac, for a later install to take up.
SectionEnd
