!macro LINKX_CHECK_PATH
  ${If} $INSTDIR != "$PROGRAMFILES64\LinkX"
    MessageBox MB_ICONSTOP "LinkX Network requires $PROGRAMFILES64\LinkX" /SD IDOK
    Abort
  ${EndIf}
!macroend

!macro LINKX_REMOVE_SERVICE
  !insertmacro LINKX_CHECK_PATH
  ClearErrors
  ReadRegStr $0 HKLM "SYSTEM\CurrentControlSet\Services\LinkXNetwork" "ImagePath"
  ${IfNot} ${Errors}
    ExecWait '"$INSTDIR\linkx-network.exe" uninstall' $0
    ${If} ${Errors}
    ${OrIf} $0 != 0
      MessageBox MB_ICONSTOP "Unable to stop LinkX Network. Please close LinkX and retry." /SD IDOK
      Abort
    ${EndIf}
  ${EndIf}
!macroend
!macro NSIS_HOOK_PREINSTALL
  !insertmacro LINKX_REMOVE_SERVICE
!macroend
!macro NSIS_HOOK_POSTINSTALL
  !insertmacro LINKX_CHECK_PATH
  ClearErrors
  ExecWait '"$INSTDIR\linkx-network.exe" install' $0
  ${If} ${Errors}
  ${OrIf} $0 != 0
    MessageBox MB_ICONSTOP "LinkX Network installation failed. Please run setup again." /SD IDOK
    Abort
  ${EndIf}
!macroend
!macro NSIS_HOOK_PREUNINSTALL
  !insertmacro LINKX_REMOVE_SERVICE
!macroend
