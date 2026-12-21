; HarnSense Native Windows Installer (NSIS Modern UI2)
; Publisher: Lustresense
Unicode True
!include "MUI2.nsh"
!include "FileFunc.nsh"

!define APP_NAME "HarnSense"
!define APP_DISPLAY "HarnSense — Unified AI Session Hub"
!define APP_VERSION "1.2.2"
!define APP_PUBLISHER "Lustresense"
!define APP_URL "https://github.com/lustresense"
!define APP_CLI_EXE "harnsense.exe"
!define APP_GUI_EXE "harnsense-app.exe"
!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\HarnSense"
!define RUN_KEY "Software\Microsoft\Windows\CurrentVersion\Run"

Name "${APP_NAME} ${APP_VERSION}"
OutFile "${OUT_FILE}"
InstallDir "$LOCALAPPDATA\Programs\${APP_NAME}"
InstallDirRegKey HKCU "${UNINST_KEY}" "InstallLocation"
RequestExecutionLevel user
SetCompressor /SOLID lzma

!define MUI_ICON "${ICON_FILE}"
!define MUI_UNICON "${ICON_FILE}"
!define MUI_ABORTWARNING

!define MUI_WELCOMEPAGE_TITLE "Selamat Datang di Setup ${APP_NAME} v${APP_VERSION}"
!define MUI_WELCOMEPAGE_TEXT "Wizard ini akan memasang ${APP_NAME} oleh ${APP_PUBLISHER} (Pure Go Native Win32/GDI+ Unified AI Session Hub & Hermes Brain).$\r$\n$\r$\nZero CMD popups, 100% kompatibel dengan hub.db & brain/ eksisting, hemat RAM (~5-10 MB).$\r$\n$\r$\nKlik Next untuk melanjutkan."
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES

!define MUI_FINISHPAGE_RUN "$INSTDIR\${APP_GUI_EXE}"
!define MUI_FINISHPAGE_RUN_PARAMETERS "--calibrate"
!define MUI_FINISHPAGE_RUN_TEXT "Jalankan ${APP_NAME} & Calibrate Harnesses sekarang"
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"

VIProductVersion "1.2.2.0"
VIFileVersion "1.2.2.0"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductName" "${APP_NAME}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "CompanyName" "${APP_PUBLISHER}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileDescription" "${APP_DISPLAY} Installer"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileVersion" "${APP_VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductVersion" "${APP_VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "LegalCopyright" "Copyright (c) ${APP_PUBLISHER}"

Section "HarnSense Core (GUI + CLI + MCP)" SecCore
  SectionIn RO
  ; Close running instances cleanly before overwriting
  nsExec::ExecToStack 'taskkill /F /IM ${APP_GUI_EXE}'
  Pop $0
  Pop $1
  nsExec::ExecToStack 'taskkill /F /IM harn-app.exe'
  Pop $0
  Pop $1

  SetOutPath "$INSTDIR"
  File "${BIN_CLI}"
  File "${BIN_GUI}"

  SetOutPath "$INSTDIR\assets"
  File "${ICON_WHITE}"
  File "${ICON_BLACK}"
  File "${ICON_COLOR}"

  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; Start Menu Shortcut
  CreateDirectory "$SMPROGRAMS\${APP_NAME}"
  CreateShortcut "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk" "$INSTDIR\${APP_GUI_EXE}" "" "$INSTDIR\assets\harnsense-white.ico" 0
  CreateShortcut "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk" "$INSTDIR\Uninstall.exe" "" "$INSTDIR\assets\harnsense-white.ico" 0

  ; Add/Remove Programs Registration
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayName" "${APP_DISPLAY}"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayVersion" "${APP_VERSION}"
  WriteRegStr HKCU "${UNINST_KEY}" "Publisher" "${APP_PUBLISHER}"
  WriteRegStr HKCU "${UNINST_KEY}" "URLInfoAbout" "${APP_URL}"
  WriteRegStr HKCU "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\${APP_GUI_EXE},0"
  WriteRegStr HKCU "${UNINST_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${UNINST_KEY}" "EstimatedSize" "$0"
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoRepair" 1
SectionEnd

Section "Tambahkan harnsense CLI ke User PATH" SecPath
  nsExec::ExecToStack 'powershell -NoProfile -ExecutionPolicy Bypass -Command "$$p=[Environment]::GetEnvironmentVariable(\"Path\",\"User\"); if($$p -notlike \"*$INSTDIR*\"){ [Environment]::SetEnvironmentVariable(\"Path\", ($$p.TrimEnd(\";\") + \";$INSTDIR\").TrimStart(\";\"), \"User\") }"'
  Pop $0
  Pop $1
SectionEnd

Section "Desktop Shortcut" SecDesktop
  CreateShortcut "$DESKTOP\${APP_NAME}.lnk" "$INSTDIR\${APP_GUI_EXE}" "" "$INSTDIR\assets\harnsense-white.ico" 0
SectionEnd

Section "Autostart Minimized di Windows Tray" SecAutostart
  DeleteRegValue HKCU "${RUN_KEY}" "HARN"
  WriteRegStr HKCU "${RUN_KEY}" "${APP_NAME}" '"$INSTDIR\${APP_GUI_EXE}" --minimized'
SectionEnd

!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${SecCore} "Aplikasi Desktop HarnSense (Win32/GDI+ & Tray) + CLI/MCP server."
  !insertmacro MUI_DESCRIPTION_TEXT ${SecPath} "Memungkinkan perintah `harnsense` langsung dari terminal mana pun."
  !insertmacro MUI_DESCRIPTION_TEXT ${SecDesktop} "Buat shortcut HarnSense di Desktop."
  !insertmacro MUI_DESCRIPTION_TEXT ${SecAutostart} "Jalankan HarnSense otomatis di System Tray saat login Windows."
!insertmacro MUI_FUNCTION_DESCRIPTION_END

Section "Uninstall"
  nsExec::ExecToStack 'taskkill /F /IM ${APP_GUI_EXE}'
  Pop $0
  Pop $1
  nsExec::ExecToStack '"$INSTDIR\${APP_CLI_EXE}" uninstall-cleanup'
  Pop $0
  Pop $1

  ; Remove from User PATH cleanly
  nsExec::ExecToStack 'powershell -NoProfile -ExecutionPolicy Bypass -Command "$$p=[Environment]::GetEnvironmentVariable(\"Path\",\"User\"); if($$p){ $$parts=$$p.Split(\";\") | Where-Object { $$_ -and $$_ -ne \"$INSTDIR\" }; [Environment]::SetEnvironmentVariable(\"Path\", ($$parts -join \";\"), \"User\") }"'
  Pop $0
  Pop $1

  Delete "$DESKTOP\${APP_NAME}.lnk"
  RMDir /r "$SMPROGRAMS\${APP_NAME}"
  Delete "$INSTDIR\${APP_CLI_EXE}"
  Delete "$INSTDIR\${APP_GUI_EXE}"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir /r "$INSTDIR\assets"
  RMDir "$INSTDIR"

  DeleteRegValue HKCU "${RUN_KEY}" "${APP_NAME}"
  DeleteRegValue HKCU "${RUN_KEY}" "HARN"
  DeleteRegKey HKCU "${UNINST_KEY}"
SectionEnd
