; DevBridge Native Windows Installer (NSIS Modern UI2 - Production Hardened)
Unicode True
!include "MUI2.nsh"
!include "FileFunc.nsh"

!define APP_NAME "DevBridge"
!define APP_VERSION "0.0.19"
!define APP_PUBLISHER "Lustresense"
!define APP_EXE "DevBridge.exe"
!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\DevBridge"
!define RUN_KEY "Software\Microsoft\Windows\CurrentVersion\Run"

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
!define MUI_WELCOMEPAGE_TEXT "Wizard ini akan memasang ${APP_NAME} oleh ${APP_PUBLISHER} (Native Remote MCP Bridge) di komputer Anda.$\r$\n$\r$\nAnda bebas memilih lokasi folder instalasi, shortcut Desktop, dan opsi Autostart Windows.$\r$\n$\r$\nKlik Next untuk melanjutkan."
!insertmacro MUI_PAGE_WELCOME

; Components Page (Optional Desktop Shortcut & Autostart)
!insertmacro MUI_PAGE_COMPONENTS

; Directory Page (User chooses install folder freely!)
!insertmacro MUI_PAGE_DIRECTORY

; Instfiles Page
!insertmacro MUI_PAGE_INSTFILES

; Finish Page (Option to launch DevBridge immediately)
!define MUI_FINISHPAGE_RUN "$INSTDIR\${APP_EXE}"
!define MUI_FINISHPAGE_RUN_TEXT "Jalankan ${APP_NAME} sekarang"
!insertmacro MUI_PAGE_FINISH

; Uninstaller Pages
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"

; PE Version Info (visible in Windows File Properties -> Details)
VIProductVersion "0.0.19.0"
VIFileVersion "0.0.19.0"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductName" "${APP_NAME}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "CompanyName" "${APP_PUBLISHER}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileDescription" "${APP_NAME} Native Windows Installer"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileVersion" "${APP_VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductVersion" "${APP_VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "LegalCopyright" "Copyright (c) ${APP_PUBLISHER}"

Section "DevBridge Core App (Wajib)" SecCore
  SectionIn RO

  ; Stop DevBridge's own cloudflared (without touching unrelated tunnels) & running DevBridge instances
  IfFileExists "$INSTDIR\${APP_EXE}" 0 skip_stop_install
    nsExec::ExecToLog '"$INSTDIR\${APP_EXE}" --stop-children'
  skip_stop_install:
  nsExec::ExecToLog 'taskkill /F /T /IM DevBridge.exe'
  nsExec::ExecToLog 'taskkill /F /T /IM devbridge.exe'
  nsExec::ExecToLog 'taskkill /F /T /IM devbridge-ui.exe'
  Sleep 600

  SetOutPath "$INSTDIR"
  File "${BIN_FILE}"
  File "${ICON_FILE}"

  ; Write native Windows Uninstaller
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; Start Menu Shortcuts (set Start-In to $TEMP so Windows never locks $INSTDIR)
  SetOutPath "$TEMP"
  CreateDirectory "$SMPROGRAMS\${APP_NAME}"
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\devbridge.ico" 0
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk" "$INSTDIR\Uninstall.exe" "" "$INSTDIR\devbridge.ico" 0
  SetOutPath "$INSTDIR"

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
  CreateShortCut "$DESKTOP\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\devbridge.ico" 0
  SetOutPath "$INSTDIR"
SectionEnd

Section "Jalankan otomatis saat login Windows (Autostart)" SecAutostart
  WriteRegStr HKCU "${RUN_KEY}" "${APP_NAME}" '"$INSTDIR\${APP_EXE}" --daemon'
SectionEnd

; Descriptions for Components page
!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${SecCore} "Aplikasi utama DevBridge oleh Lustresense (Native Win32 UI + MCP Daemon + Uninstaller resmi di Windows Settings -> Apps)."
  !insertmacro MUI_DESCRIPTION_TEXT ${SecDesktop} "Tambahkan ikon shortcut DevBridge di Desktop."
  !insertmacro MUI_DESCRIPTION_TEXT ${SecAutostart} "Nyalakan background daemon DevBridge secara otomatis saat login Windows."
!insertmacro MUI_FUNCTION_DESCRIPTION_END

Section "Uninstall"
  ; Detach uninstaller working directory from $INSTDIR so RMDir $INSTDIR always succeeds
  SetOutPath "$TEMP"

  ; 1. Force-stop DevBridge's own cloudflared (never unrelated tunnels!) & ALL DevBridge processes
  IfFileExists "$INSTDIR\${APP_EXE}" 0 skip_stop_uninst
    nsExec::ExecToLog '"$INSTDIR\${APP_EXE}" --stop-children'
  skip_stop_uninst:
  nsExec::ExecToLog 'taskkill /F /T /IM DevBridge.exe'
  nsExec::ExecToLog 'taskkill /F /T /IM devbridge.exe'
  nsExec::ExecToLog 'taskkill /F /T /IM devbridge-ui.exe'
  nsExec::ExecToLog 'schtasks /Delete /TN "DevBridge" /F'
  nsExec::ExecToLog 'schtasks /Delete /TN "DevBridgeDaemon" /F'
  Sleep 800

  ; 2. Ask user whether to Clean Purge ALL data/config + /devbridge route OR keep config/data
  MessageBox MB_YESNO|MB_ICONQUESTION \
    "Apakah Anda juga ingin MENGHAPUS SEMUA DATA & CONFIG DevBridge (Clean Purge Total)?$\r$\n$\r$\n• YES = Hapus %LOCALAPPDATA%\DevBridge & bersihkan blok /devbridge di ~/.cloudflared/config.yml (tunnel Cloudflare lain Anda tetap 100% aman).$\r$\n• NO = Hapus aplikasi & shortcut saja, simpan config untuk reinstall nanti." \
    /SD IDNO IDNO skip_purge

  ; Run DevBridge.exe --purge-data-only BEFORE deleting the binary so Go cleanly removes only # BEGIN..END DEVBRIDGE PATH ROUTE
  IfFileExists "$INSTDIR\${APP_EXE}" 0 manual_purge
    nsExec::ExecToLog '"$INSTDIR\${APP_EXE}" --purge-data-only'
    Sleep 400
  manual_purge:
    RMDir /r "$LOCALAPPDATA\DevBridge"

  skip_purge:
  ; 3. Remove Startup & Windows Settings -> Apps Registry Entries
  DeleteRegValue HKCU "${RUN_KEY}" "${APP_NAME}"
  DeleteRegKey HKCU "${UNINST_KEY}"

  ; 4. Remove Shortcuts
  Delete "$DESKTOP\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk"
  RMDir "$SMPROGRAMS\${APP_NAME}"

  ; 5. Delete installed files and installation directory cleanly
  Delete "$INSTDIR\${APP_EXE}"
  Delete "$INSTDIR\devbridge.ico"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
SectionEnd
