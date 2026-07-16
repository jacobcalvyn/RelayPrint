!include "LogicLib.nsh"

!macro RunRelayPrintFirewallSetup ACTION PROGRAM_PATH
  File /oname=$PLUGINSDIR\relayprint-firewall.ps1 "${BUILD_RESOURCES_DIR}\configure-firewall.ps1"
  ExpandEnvStrings $R0 "%ProgramData%\RelayPrint\logs\installer.log"
  nsExec::ExecToLog 'powershell.exe -NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$PLUGINSDIR\relayprint-firewall.ps1" -Action "${ACTION}" -ProgramPath "${PROGRAM_PATH}" -LogPath "$R0"'
  Pop $0
!macroend

!macro customInstall
  DetailPrint "Configuring RelayPrint local-subnet firewall rules"
  !insertmacro RunRelayPrintFirewallSetup "Install" "$INSTDIR\resources\bin\relayprint-agent.exe"
  ${If} $0 != 0
    DetailPrint "RelayPrint firewall configuration failed with exit code $0"
    MessageBox MB_ICONEXCLAMATION|MB_OK "RelayPrint was installed, but its Windows Firewall rules could not be verified (code $0). LAN hosting may not work until this is fixed.$\r$\n$\r$\nDetails: $R0"
  ${Else}
    DetailPrint "RelayPrint local-subnet firewall rules are active"
  ${EndIf}
!macroend

!macro customUnInstall
  DetailPrint "Removing RelayPrint local-subnet firewall rules"
  !insertmacro RunRelayPrintFirewallSetup "Uninstall" "$INSTDIR\resources\bin\relayprint-agent.exe"
  ${If} $0 != 0
    DetailPrint "RelayPrint firewall cleanup failed with exit code $0; see $R0"
  ${EndIf}
!macroend
