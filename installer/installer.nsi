; AccelHub Windows 安装脚本(NSIS,精简界面版)
; 编译:makensis /DACCelHUB_EXE=<accelhub.exe 绝对路径> installer.nsi
; 产物:../dist/accelhub-setup.exe
;
; 说明:electron-builder 定制 NSIS 包不含完整 MUI2 页面宏,
; 故采用精简界面(安装/卸载逻辑完整,无向导页)。
!define APP_NAME    "AccelHub"
!define APP_EXE     "accelhub.exe"
!define APP_WEB    "http://127.0.0.1:8787"
!define SVC_NAME    "AccelHub"

Unicode True
ManifestDPIAware True
CRCCheck On
RequestExecutionLevel admin
ShowInstDetails show
InstallDir "$PROGRAMFILES\${APP_NAME}"
BrandingText "AccelHub — GitHub & Docker Hub 加速"
InstallDirRegKey HKLM "Software\${APP_NAME}" "InstallDir"

Name "${APP_NAME} — GitHub & Docker Hub 加速"
OutFile "..\dist\accelhub-setup.exe"
VIProductVersion "1.0.0.0"
VIAddVersionKey "ProductName" "${APP_NAME}"
VIAddVersionKey "FileDescription" "GitHub & Docker Hub 访问加速"
VIAddVersionKey "LegalCopyright" "MIT License"

; ------ 安装 ------
Section "安装 AccelHub" SecMain
  SectionIn RO
  SetOutPath "$INSTDIR"
  File "${ACCelHUB_EXE}"
  File /r "..\assets"

  ; 安装目录写注册表(升级/卸载定位)
  WriteRegStr HKLM "Software\${APP_NAME}" "InstallDir" "$INSTDIR"
  WriteRegStr HKLM "Software\${APP_NAME}" "Version" "1.0.0"

  ; 卸载器
  WriteUninstaller "$INSTDIR\uninstall.exe"

  ; 安装 Windows 服务(安装器已提权,直接执行)
  DetailPrint "安装 Windows 服务 ${SVC_NAME} …"
  nsExec::ExecToLog '"$INSTDIR\${APP_EXE}" -action service -service-op install -config "$INSTDIR\assets\domains.yaml"'
  Pop $0
  IntCmp $0 0 +3
  DetailPrint "服务安装失败(代码 $0),可稍后手动启用加速"
  Goto svcDone
  DetailPrint "服务已安装"
svcDone:

  ; 启动服务
  DetailPrint "启动服务 …"
  nsExec::ExecToLog "net start ${SVC_NAME}"

  ; 开始菜单与桌面快捷方式(.lnk 目标为 URL,双击即用浏览器打开管理界面)
  CreateDirectory "$SMPROGRAMS\${APP_NAME}"
  CreateShortcut "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk" "${APP_WEB}"
  CreateShortcut "$SMPROGRAMS\${APP_NAME}\卸载 ${APP_NAME}.lnk" "$INSTDIR\uninstall.exe"
  CreateShortcut "$DESKTOP\${APP_NAME}.lnk" "${APP_WEB}"
SectionEnd

; ------ 卸载 ------
Section "Uninstall"
  ; 1. 还原系统 hosts(移除本工具标记块)
  DetailPrint "还原系统 hosts …"
  nsExec::ExecToLog '"$INSTDIR\${APP_EXE}" -action disable'
  Pop $0

  ; 2. 停止并卸载服务
  DetailPrint "停止并卸载服务 ${SVC_NAME} …"
  nsExec::ExecToLog "net stop ${SVC_NAME}"
  Pop $0
  nsExec::ExecToLog '"$INSTDIR\${APP_EXE}" -action service -service-op uninstall -config "$INSTDIR\assets\domains.yaml"'
  Pop $0

  ; 3. 清理文件与快捷方式
  Delete "$INSTDIR\${APP_EXE}"
  RMDir /r "$INSTDIR\assets"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"

  Delete "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\卸载 ${APP_NAME}.lnk"
  RMDir "$SMPROGRAMS\${APP_NAME}"
  Delete "$DESKTOP\${APP_NAME}.lnk"

  DeleteRegKey HKLM "Software\${APP_NAME}"
SectionEnd
