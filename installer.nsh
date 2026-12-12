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
LangString FUMI_UN_DATA_LEFT ${LANG_ENGLISH} "Some of Fumi's data could not be removed: passwords in Windows Credential Manager, or mail in a folder chosen for it. The accounts and settings stay; install Fumi again and uninstall it to remove them."
LangString FUMI_UN_DATA_LEFT ${LANG_SIMPCHINESE} "部分 Fumi 数据未能删除：Windows 凭据管理器中的密码，或另选文件夹中的邮件。账户和设置已保留，重新安装 Fumi 后再卸载即可删除。"

; NSIS's Chinese pages ask for SimSun, which Windows 11 doesn't always
; have, and then show boxes. Microsoft YaHei UI comes with Windows.
SetFont /LANG=${LANG_SIMPCHINESE} "Microsoft YaHei UI" 9

Var RemoveData
Var RemoveDataBox

; MyGo's installer registers every scheme of urlSchemes in
; HKCU\Software\Classes and its uninstaller deletes the key. mailto is
; there for macOS; on Windows Fumi opens mailto links only once the user
; picks it in Default apps (mailto_windows.go). So the installer and the
; uninstaller put the key back as it was before them.
Var MailKey
Var MailName
Var MailHasName
Var MailProto
Var MailHasProto
Var MailCmd
Var MailHasCmd

!macro FumiSaveMailto
  StrCpy $MailKey 0
  StrCpy $MailHasName 0
  StrCpy $MailHasProto 0
  StrCpy $MailHasCmd 0
  ClearErrors
  EnumRegKey $0 HKCU "Software\Classes\mailto" 0
  ${IfNot} ${Errors}
    StrCpy $MailKey 1
  ${EndIf}
  ClearErrors
  ReadRegStr $MailName HKCU "Software\Classes\mailto" ""
  ${IfNot} ${Errors}
    StrCpy $MailHasName 1
  ${EndIf}
  ClearErrors
  ReadRegStr $MailProto HKCU "Software\Classes\mailto" "URL Protocol"
  ${IfNot} ${Errors}
    StrCpy $MailHasProto 1
  ${EndIf}
  ClearErrors
  ReadRegStr $MailCmd HKCU "Software\Classes\mailto\shell\open\command" ""
  ${IfNot} ${Errors}
    StrCpy $MailHasCmd 1
  ${EndIf}
!macroend

!macro FumiRestoreMailto
  ${If} $MailKey == 1
    ${If} $MailHasName == 1
      WriteRegStr HKCU "Software\Classes\mailto" "" $MailName
    ${Else}
      DeleteRegValue HKCU "Software\Classes\mailto" ""
    ${EndIf}
    ${If} $MailHasProto == 1
      WriteRegStr HKCU "Software\Classes\mailto" "URL Protocol" $MailProto
    ${Else}
      DeleteRegValue HKCU "Software\Classes\mailto" "URL Protocol"
    ${EndIf}
    ${If} $MailHasCmd == 1
      WriteRegStr HKCU "Software\Classes\mailto\shell\open\command" "" $MailCmd
    ${Else}
      DeleteRegKey HKCU "Software\Classes\mailto\shell\open\command"
      DeleteRegKey /ifempty HKCU "Software\Classes\mailto\shell\open"
      DeleteRegKey /ifempty HKCU "Software\Classes\mailto\shell"
    ${EndIf}
  ${Else}
    DeleteRegKey HKCU "Software\Classes\mailto"
  ${EndIf}
!macroend

!macro customInit
  !insertmacro FumiSaveMailto
!macroend

!macro customInstall
  !insertmacro FumiRestoreMailto
!macroend

!macro customUnInstallBefore
  !insertmacro FumiSaveMailto
!macroend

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
; folders go, and the cache may be in a folder the user chose: Fumi
; deletes them while it is still there to ask. When it cannot, the data
; folder stays, as it names what is left.
!macro customUnInstall
  !insertmacro FumiRestoreMailto
  ; What Settings registered to make Fumi the default email app.
  DeleteRegKey HKCU "Software\Classes\Fumi.mailto"
  DeleteRegKey HKCU "Software\Fumi\Capabilities"
  DeleteRegKey /ifempty HKCU "Software\Fumi"
  DeleteRegValue HKCU "Software\RegisteredApplications" "Fumi"
  ${If} $RemoveData == ${BST_CHECKED}
    nsExec::Exec '"$INSTDIR\Fumi.exe" -remove-data'
    Pop $0
    ${If} $0 == 0
      RMDir /r "$APPDATA\Fumi"
    ${Else}
      MessageBox MB_OK|MB_ICONEXCLAMATION "$(FUMI_UN_DATA_LEFT)" /SD IDOK
    ${EndIf}
    RMDir /r "$LOCALAPPDATA\Fumi"
  ${EndIf}
!macroend
