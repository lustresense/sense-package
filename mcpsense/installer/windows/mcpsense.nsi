; MCPSense Native Windows Installer (NSIS Modern UI2 - Production Hardened)
Unicode True
!include "MUI2.nsh"
!include "FileFunc.nsh"

!define APP_NAME "MCPSense"
!define APP_VERSION "0.5.4"
!define APP_PUBLISHER "Lustresense"
!define APP_EXE "mcpsense.exe"
!define APP_UI_EXE "mcpsense-ui.exe"
!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\MCPSense"
!define RUN_KEY "Software\Microsoft\Windows\CurrentVersion\Run"
!define APP_PATHS_KEY "Software\Microsoft\Windows\CurrentVersion\App Paths\mcpsense.exe"

Name "${APP_NAME} ${APP_VERSION}"
OutFile "${OUT_FILE}"
InstallDir "$LOCALAPPDATA\Programs\${APP_NAME}"
InstallDirRegKey HKCU "${UNINST_KEY}" "InstallLocation"
RequestExecutionLevel user
SetCompressor /SOLID lzma

; Icons
!define MUI_ICON "${ICON_FILE}"
!define MUI_UNICON "${ICON_FILE}"
!define MUI_ABORTWARNING

; Welcome Page
!define MUI_WELCOMEPAGE_TITLE "Selamat Datang di Setup ${APP_NAME} v${APP_VERSION}"
!define MUI_WELCOMEPAGE_TEXT "Wizard ini akan memasang ${APP_NAME} oleh ${APP_PUBLISHER} (Native Win32/GDI+ MCP Control Console & Auto-Detect BridgeSense/FigCraft/HARN).$\r$\n$\r$\nAnda bebas memilih lokasi folder instalasi, shortcut Desktop, dan opsi Autostart Windows.$\r$\n$\r$\nKlik Next untuk melanjutkan."
!insertmacro MUI_PAGE_WELCOME

; Components Page
!insertmacro MUI_PAGE_COMPONENTS

; Directory Page (User chooses install folder freely!)
!insertmacro MUI_PAGE_DIRECTORY

; Instfiles Page
!insertmacro MUI_PAGE_INSTFILES

; Finish Page
!define MUI_FINISHPAGE_RUN "$INSTDIR\${APP_EXE}"
!define MUI_FINISHPAGE_RUN_TEXT "Jalankan ${APP_NAME} sekarang"
!insertmacro MUI_PAGE_FINISH

; Uninstaller Pages
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"

; PE Version Info (visible in Windows File Properties -> Details)
VIProductVersion "0.5.4.0"
VIFileVersion "0.5.4.0"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductName" "${APP_NAME}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "CompanyName" "${APP_PUBLISHER}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileDescription" "${APP_NAME} Native Windows Installer"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileVersion" "${APP_VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductVersion" "${APP_VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "LegalCopyright" "Copyright (c) ${APP_PUBLISHER}"

Section "MCPSense Core App (Wajib)" SecCore
  SectionIn RO

  ; Stop running MCPSense instances (never touches FigCraft, HARN, DevBridge, or cloudflared)
  nsExec::ExecToLog 'taskkill /F /IM mcpsense-ui.exe'
  nsExec::ExecToLog 'taskkill /F /IM mcpsense.exe'
  Sleep 500

  SetOutPath "$INSTDIR"
  File "${BIN_DAEMON}"
  File "${BIN_UI}"
  File "${ICON_FILE}"
  File "${EXAMPLE_TOML}"

  ; Preserve existing mcpsense.toml on upgrade; seed from example on fresh install
  IfFileExists "$INSTDIR\mcpsense.toml" skip_seed_toml 0
    CopyFiles /SILENT "$INSTDIR\mcpsense.example.toml" "$INSTDIR\mcpsense.toml"
  skip_seed_toml:

  ; Write native Windows Uninstaller
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; Start Menu Shortcuts (Start-In set to $TEMP so Windows never locks $INSTDIR)
  SetOutPath "$TEMP"
  CreateDirectory "$SMPROGRAMS\${APP_NAME}"
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\mcpsense-white.ico" 0
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk" "$INSTDIR\Uninstall.exe" "" "$INSTDIR\mcpsense-white.ico" 0
  SetOutPath "$INSTDIR"

  ; Register App Paths
  WriteRegStr HKCU "${APP_PATHS_KEY}" "" "$INSTDIR\${APP_EXE}"
  WriteRegStr HKCU "${APP_PATHS_KEY}" "Path" "$INSTDIR"

  ; Register cleanly in Windows Settings -> Apps -> Installed Apps (HKCU)
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayName" "${APP_NAME}"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayVersion" "${APP_VERSION}"
  WriteRegStr HKCU "${UNINST_KEY}" "Publisher" "${APP_PUBLISHER}"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\${APP_EXE},0"
  WriteRegStr HKCU "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINST_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${UNINST_KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoRepair" 1

  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKCU "${UNINST_KEY}" "EstimatedSize" "$0"
SectionEnd

Section "Shortcut di Desktop" SecDesktop
  SetOutPath "$TEMP"
  CreateShortCut "$DESKTOP\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\mcpsense-white.ico" 0
  SetOutPath "$INSTDIR"
SectionEnd

Section "Jalankan otomatis saat login Windows (Autostart)" SecAutostart
  WriteRegStr HKCU "${RUN_KEY}" "${APP_NAME}" '"$INSTDIR\${APP_EXE}"'
SectionEnd

!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${SecCore} "Aplikasi utama MCPSense oleh Lustresense (Background Tray Daemon + Native Win32/GDI+ UI + Uninstaller resmi di Windows Settings -> Apps)."
  !insertmacro MUI_DESCRIPTION_TEXT ${SecDesktop} "Tambahkan ikon shortcut MCPSense di Desktop."
  !insertmacro MUI_DESCRIPTION_TEXT ${SecAutostart} "Nyalakan background tray MCPSense secara otomatis saat login Windows."
!insertmacro MUI_FUNCTION_DESCRIPTION_END

Section "Uninstall"
  ; Detach working directory from $INSTDIR so RMDir $INSTDIR always succeeds
  SetOutPath "$TEMP"

  ; 1. Stop MCPSense UI & background daemon ONLY (never touches FigCraft, HARN, DevBridge, cloudflared)
  nsExec::ExecToLog 'taskkill /F /IM mcpsense-ui.exe'
  nsExec::ExecToLog 'taskkill /F /IM mcpsense.exe'
  nsExec::ExecToLog 'schtasks /Delete /TN "MCPSense" /F'
  Sleep 600

  ; 2. Ask user whether to Clean Purge config/logs OR keep mcpsense.toml for reinstall
  MessageBox MB_YESNO|MB_ICONQUESTION \
    "Apakah Anda juga ingin MENGHAPUS SEMUA CONFIG & LOG MCPSense (Clean Purge Total)?$\r$\n$\r$\n• YES = Hapus mcpsense.toml, backup, dan folder logs (FigCraft, HARN, DevBridge, dan cloudflared tetap 100% aman).$\r$\n• NO = Hapus aplikasi & shortcut saja, simpan mcpsense.toml untuk reinstall nanti." \
    /SD IDNO IDNO skip_purge

  Delete "$INSTDIR\mcpsense.toml"
  Delete "$INSTDIR\mcpsense.toml.bak"
  Delete "$INSTDIR\tunnel.paused"
  RMDir /r "$INSTDIR\logs"

  skip_purge:
  ; 3. Remove Startup, App Paths & Windows Settings -> Apps Registry Entries
  DeleteRegValue HKCU "${RUN_KEY}" "${APP_NAME}"
  DeleteRegKey HKCU "${APP_PATHS_KEY}"
  DeleteRegKey HKCU "${UNINST_KEY}"

  ; 4. Remove Shortcuts (both new folder and legacy root Programs shortcut)
  Delete "$DESKTOP\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk"
  RMDir "$SMPROGRAMS\${APP_NAME}"

  ; 5. Delete installed files and installation directory cleanly
  Delete "$INSTDIR\${APP_EXE}"
  Delete "$INSTDIR\${APP_UI_EXE}"
  Delete "$INSTDIR\mcpsense-white.ico"
  Delete "$INSTDIR\mcpsense.example.toml"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
SectionEnd
