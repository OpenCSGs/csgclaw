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
!include "Win\WinError.nsh"

Var Arguments
Var DriverLog
Var DriverExitCode

LoadLanguageFile "${NSISDIR}/Contrib/Language files/English.nlf"
LoadLanguageFile "${NSISDIR}/Contrib/Language files/SimpChinese.nlf"
LangString OfferDriver ${LANG_ENGLISH} "Mounting your cloud drive requires WinFsp. Install it now with administrator permission? Choose No to skip it and continue installing CSGClaw."
LangString OfferDriver ${LANG_SIMPCHINESE} "挂载云盘需要 WinFsp，安装时需要管理员授权。现在安装吗？选择“否”可跳过并继续安装 CSGClaw。"
LangString DriverLaunchFailed ${LANG_ENGLISH} "Could not start Windows Installer (msiexec.exe) to install WinFsp."
LangString DriverLaunchFailed ${LANG_SIMPCHINESE} "无法启动 Windows Installer（msiexec.exe），WinFsp 安装尚未开始。"
LangString DriverFailed ${LANG_ENGLISH} "WinFsp installation failed (Windows Installer error $DriverExitCode)."
LangString DriverFailed ${LANG_SIMPCHINESE} "WinFsp 安装失败（Windows Installer 错误码 $DriverExitCode）。"
LangString DriverMissing ${LANG_ENGLISH} "WinFsp setup finished, but CSGClaw could not find ${WINFSP_DLL}."
LangString DriverMissing ${LANG_SIMPCHINESE} "WinFsp 安装结束后，CSGClaw 未检测到 ${WINFSP_DLL}。"
LangString DriverLogPath ${LANG_ENGLISH} "See the installation log at $DriverLog"
LangString DriverLogPath ${LANG_SIMPCHINESE} "安装日志保存在 $DriverLog"
LangString DriverRetry ${LANG_ENGLISH} "CSGClaw setup will continue. You can retry when you mount your cloud drive."
LangString DriverRetry ${LANG_SIMPCHINESE} "CSGClaw 将继续安装。挂载云盘时可以重新安装 WinFsp。"
LangString DriverRestart ${LANG_ENGLISH} "Restart Windows after setup to finish installing WinFsp."
LangString DriverRestart ${LANG_SIMPCHINESE} "请在安装结束后重启 Windows，以完成 WinFsp 安装。"

!macro IfWinFspInstalled target
  ReadRegStr $0 HKLM32 "SOFTWARE\WinFsp" "InstallDir"
  ${If} $0 != ""
    IfFileExists "$0\bin\${WINFSP_DLL}" ${target}
  ${EndIf}
!macroend

Section
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  ${GetParameters} $Arguments
  ; Squirrel's updater and deployment tools pass command-line options.
  ; Forward them without showing prerequisite UI.
  StrCmp $Arguments "" 0 application
  !insertmacro IfWinFspInstalled application

  MessageBox MB_YESNO|MB_ICONQUESTION "$(OfferDriver)" IDNO application
  File /oname=WinFsp.msi "${WINFSP_MSI}"
  ${GetBaseName} "$PLUGINSDIR" $0
  StrCpy $DriverLog "$TEMP\CSGClaw-WinFsp-$0.log"
  ; Windows Installer requests elevation for the driver. Squirrel runs as the current user.
  ClearErrors
  ExecWait '"$SYSDIR\msiexec.exe" /i "$PLUGINSDIR\WinFsp.msi" /qb /norestart /L*v "$DriverLog"' $DriverExitCode
  ${If} ${Errors}
    MessageBox MB_OK|MB_ICONINFORMATION "$(DriverLaunchFailed)$\r$\n$(DriverRetry)"
    Goto application
  ${ElseIf} $DriverExitCode == ${ERROR_INSTALL_USEREXIT}
  ${OrIf} $DriverExitCode == ${ERROR_CANCELLED}
    Goto driverDone
  ${ElseIf} $DriverExitCode == ${ERROR_SUCCESS_REBOOT_REQUIRED}
  ${OrIf} $DriverExitCode == ${ERROR_SUCCESS_REBOOT_INITIATED}
    MessageBox MB_OK|MB_ICONINFORMATION "$(DriverRestart)"
    Goto driverDone
  ${ElseIf} $DriverExitCode == ${ERROR_SUCCESS}
    !insertmacro IfWinFspInstalled driverDone
    StrCpy $1 "$(DriverMissing)"
  ${Else}
    StrCpy $1 "$(DriverFailed)"
  ${EndIf}
  ${If} ${FileExists} "$DriverLog"
    StrCpy $1 "$1$\r$\n$(DriverLogPath)"
  ${EndIf}
  MessageBox MB_OK|MB_ICONINFORMATION "$1$\r$\n$(DriverRetry)"
  Goto application

  driverDone:
  Delete "$DriverLog"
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
