; Fumi's own steps in the Windows installer, which mygo build includes
; (windows.installerInclude in mygo.json).
!include "nsDialogs.nsh"

LangString FUMI_UN_TITLE ${LANG_ENGLISH} "Uninstall Fumi"
LangString FUMI_UN_TITLE ${LANG_SIMPCHINESE} "卸载 Fumi"
LangString FUMI_UN_SUBTITLE ${LANG_ENGLISH} "Choose what to remove."
LangString FUMI_UN_SUBTITLE ${LANG_SIMPCHINESE} "选择要删除的内容。"
LangString FUMI_UN_DATA ${LANG_ENGLISH} "Also remove the accounts, passwords, settings and mail kept on this computer"
LangString FUMI_UN_DATA ${LANG_SIMPCHINESE} "同时删除这台电脑上的账户、密码、设置和邮件"
LangString FUMI_UN_DATA_NOTE ${LANG_ENGLISH} "Mail on the servers stays."
LangString FUMI_UN_DATA_NOTE ${LANG_SIMPCHINESE} "服务器上的邮件不受影响。"

; NSIS's Chinese pages ask for SimSun, which Windows 11 doesn't always
; have, and then show boxes. Microsoft YaHei UI comes with Windows.
SetFont /LANG=${LANG_SIMPCHINESE} "Microsoft YaHei UI" 9

Var RemoveData
Var RemoveDataBox

!macro customUnPage
  !insertmacro MUI_HEADER_TEXT "$(FUMI_UN_TITLE)" "$(FUMI_UN_SUBTITLE)"
  nsDialogs::Create 1018
  Pop $0
  ${NSD_CreateCheckbox} 0 0 100% 12u "$(FUMI_UN_DATA)"
  Pop $RemoveDataBox
  ${NSD_CreateLabel} 12u 14u 100% 12u "$(FUMI_UN_DATA_NOTE)"
  Pop $0
  nsDialogs::Show
!macroend

!macro customUnPageLeave
  ${NSD_GetState} $RemoveDataBox $RemoveData
!macroend

; The passwords are in Credential Manager, which keeps them after the
; folders go: Fumi deletes them while it is still there to ask.
!macro customUnInstall
  ; What Settings registered to make Fumi the default email app.
  DeleteRegKey HKCU "Software\Classes\Fumi.mailto"
  DeleteRegKey HKCU "Software\Fumi\Capabilities"
  DeleteRegKey /ifempty HKCU "Software\Fumi"
  DeleteRegValue HKCU "Software\RegisteredApplications" "Fumi"
  ${If} $RemoveData == ${BST_CHECKED}
    nsExec::Exec '"$INSTDIR\Fumi.exe" -forget-secrets'
    Pop $0
    RMDir /r "$APPDATA\Fumi"
    RMDir /r "$LOCALAPPDATA\Fumi"
  ${EndIf}
!macroend
