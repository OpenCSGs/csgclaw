Unicode true
RequestExecutionLevel user
SilentInstall silent
SetCompress off
Name "CSGClaw Setup"
Caption "CSGClaw"
Icon "${SETUP_ICON}"
OutFile "${OUTPUT_EXE}"
VIProductVersion "${PRODUCT_VERSION}.0"
VIAddVersionKey /LANG=1033 "ProductName" "CSGClaw"
VIAddVersionKey /LANG=1033 "FileDescription" "CSGClaw Desktop Setup"
VIAddVersionKey /LANG=1033 "FileVersion" "${PRODUCT_VERSION}"
VIAddVersionKey /LANG=1033 "LegalCopyright" "OpenCSG"

!include "FileFunc.nsh"
!include "LogicLib.nsh"
LoadLanguageFile "${NSISDIR}/Contrib/Language files/English.nlf"
LoadLanguageFile "${NSISDIR}/Contrib/Language files/SimpChinese.nlf"
LangString OfferDriver ${LANG_ENGLISH} "Mounting your cloud drive requires WinFsp. Install it now? Choose No to continue installing CSGClaw without it."
LangString OfferDriver ${LANG_SIMPCHINESE} "挂载云盘需要 WinFsp。现在安装吗？选择“否”可跳过并继续安装 CSGClaw。"
LangString DriverFailed ${LANG_ENGLISH} "WinFsp setup did not complete. You can install it later to mount your cloud drive. CSGClaw setup will continue."
LangString DriverFailed ${LANG_SIMPCHINESE} "WinFsp 安装未完成。你可以稍后安装驱动来挂载云盘。CSGClaw 将继续安装。"
LangString DriverRestart ${LANG_ENGLISH} "Restart Windows after setup to finish installing WinFsp."
LangString DriverRestart ${LANG_SIMPCHINESE} "请在安装结束后重启 Windows，以完成 WinFsp 安装。"

Var Arguments
Section
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  ${GetParameters} $Arguments
  ; Squirrel's updater and deployment tools pass command-line options.
  ; Forward them without showing prerequisite UI.
  StrCmp $Arguments "" 0 application
  SetRegView 32
  ReadRegStr $0 HKLM "SOFTWARE\WinFsp" "InstallDir"
  ${If} $0 != ""
    IfFileExists "$0\bin\${WINFSP_DLL}" application
  ${EndIf}

  MessageBox MB_YESNO|MB_ICONQUESTION "$(OfferDriver)" IDNO application
  File /oname=WinFsp.msi "${WINFSP_MSI}"
  File "install-winfsp.ps1"
  nsExec::Exec '"$SYSDIR\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File "$PLUGINSDIR\install-winfsp.ps1"'
  Pop $0
  ${If} $0 != 0
    ${If} $0 == 3010
    ${OrIf} $0 == 1641
      MessageBox MB_OK|MB_ICONINFORMATION "$(DriverRestart)"
    ${Else}
      MessageBox MB_OK|MB_ICONINFORMATION "$(DriverFailed)"
    ${EndIf}
  ${EndIf}

  application:
  File /oname=Setup.exe "${SQUIRREL_EXE}"
  ClearErrors
  ExecWait '"$PLUGINSDIR\Setup.exe" $Arguments' $0
  ${If} ${Errors}
    SetErrorLevel 1
  ${Else}
    SetErrorLevel $0
  ${EndIf}
SectionEnd
