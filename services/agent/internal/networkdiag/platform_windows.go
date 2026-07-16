//go:build windows

package networkdiag

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type platformResult struct {
	firewall            string
	profile             string
	listener            string
	detail              string
	requiresDeclaration bool
	settingsAction      bool
}

func inspectPlatform(ctx context.Context, lanPort int) platformResult {
	const script = `$ErrorActionPreference = 'Stop'
$expectedProgram = [IO.Path]::GetFullPath($env:RELAYPRINT_AGENT_PATH)
$expectedPid = [int]$env:RELAYPRINT_AGENT_PID
$expectedPort = [int]$env:RELAYPRINT_LAN_PORT
$ruleNames = @('RelayPrint-Agent-TCP', 'RelayPrint-Agent-UDP')
$rules = @(foreach ($name in $ruleNames) { Get-NetFirewallRule -PolicyStore ActiveStore -Name $name -ErrorAction SilentlyContinue })
$firewallAllowed = ($rules.Count -eq $ruleNames.Count)
$reason = ''
if (-not $firewallAllowed) {
  $reason = "expected $($ruleNames.Count) active rules, found $($rules.Count)"
}
foreach ($rule in $rules) {
  $applicationFilter = $rule | Get-NetFirewallApplicationFilter -ErrorAction Stop
  $addressFilter = $rule | Get-NetFirewallAddressFilter -ErrorAction Stop
  $validRule = $rule.Enabled -eq 'True' -and $rule.Direction -eq 'Inbound' -and $rule.Action -eq 'Allow'
  $validProgram = [string]::Equals($applicationFilter.Program, $expectedProgram, [StringComparison]::OrdinalIgnoreCase)
  $validScope = @($addressFilter.RemoteAddress) -contains 'LocalSubnet'
  $validProfiles = [string]::Equals([string]$rule.Profile, 'Any', [StringComparison]::OrdinalIgnoreCase)
  if (-not ($validRule -and $validProgram -and $validScope -and $validProfiles)) {
    $firewallAllowed = $false
    $reason = "rule $($rule.Name) has invalid state, program, remote scope, or profile coverage"
  }
}
$activePhysicalIndexes = @(Get-NetAdapter -Physical -ErrorAction SilentlyContinue | Where-Object { $_.Status -eq 'Up' } | Select-Object -ExpandProperty ifIndex)
$profileRecords = @(Get-NetConnectionProfile -ErrorAction SilentlyContinue | Where-Object { $_.IPv4Connectivity -ne 'NoTraffic' })
if ($activePhysicalIndexes.Count -gt 0) {
  $physicalProfiles = @($profileRecords | Where-Object { $activePhysicalIndexes -contains $_.InterfaceIndex })
  if ($physicalProfiles.Count -gt 0) { $profileRecords = $physicalProfiles }
}
$profiles = @($profileRecords | Select-Object -ExpandProperty NetworkCategory -Unique)
$listeners = @(Get-NetTCPConnection -State Listen -LocalPort $expectedPort -ErrorAction SilentlyContinue)
$ownedListeners = @($listeners | Where-Object { $_.OwningProcess -eq $expectedPid })
$listenerReady = $ownedListeners.Count -gt 0
$listenerAddresses = @($ownedListeners | Select-Object -ExpandProperty LocalAddress -Unique)
if (-not $listenerReady) {
  if ($reason) { $reason += '; ' }
  $reason += "agent pid $expectedPid is not listening on TCP port $expectedPort"
}
[PSCustomObject]@{
  FirewallAllowed = $firewallAllowed
  ListenerReady = $listenerReady
  ListenerAddresses = ($listenerAddresses -join ', ')
  Profiles = ($profiles -join ', ')
  Reason = $reason
} | ConvertTo-Json -Compress`
	result := platformResult{firewall: "unknown", profile: "unknown", listener: "unknown", settingsAction: true}
	executablePath, executableErr := os.Executable()
	if executableErr != nil {
		result.detail = fmt.Sprintf("resolve RelayPrint agent path: %v", executableErr)
		return result
	}
	command := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	command.Env = append(os.Environ(),
		"RELAYPRINT_AGENT_PATH="+executablePath,
		fmt.Sprintf("RELAYPRINT_AGENT_PID=%d", os.Getpid()),
		fmt.Sprintf("RELAYPRINT_LAN_PORT=%d", lanPort),
	)
	output, err := command.CombinedOutput()
	if err != nil {
		result.detail = formatPowerShellFailure("Windows firewall status query failed", output, err)
		return result
	}
	var payload struct {
		FirewallAllowed   bool   `json:"FirewallAllowed"`
		ListenerReady     bool   `json:"ListenerReady"`
		ListenerAddresses string `json:"ListenerAddresses"`
		Profiles          string `json:"Profiles"`
		Reason            string `json:"Reason"`
	}
	if err := json.Unmarshal(output, &payload); err != nil {
		result.detail = formatPowerShellFailure("Windows firewall status response was invalid", output, err)
		return result
	}
	if payload.FirewallAllowed {
		result.firewall = "allowed"
	} else {
		result.firewall = "missing"
	}
	if payload.ListenerReady {
		result.listener = "bound"
	} else {
		result.listener = "missing"
	}
	if strings.TrimSpace(payload.Profiles) != "" {
		result.profile = strings.TrimSpace(payload.Profiles)
	}
	result.detail = "Windows firewall rules, active network profile, and owning TCP listener were inspected"
	if strings.TrimSpace(payload.ListenerAddresses) != "" {
		result.detail += "; listener=" + strings.TrimSpace(payload.ListenerAddresses)
	}
	if strings.TrimSpace(payload.Reason) != "" {
		result.detail += ": " + strings.TrimSpace(payload.Reason)
	}
	return result
}

func formatPowerShellFailure(prefix string, output []byte, err error) string {
	detail := strings.Join(strings.Fields(string(output)), " ")
	if detail == "" {
		detail = err.Error()
	}
	if len(detail) > 400 {
		detail = detail[:400] + "..."
	}
	return prefix + ": " + detail
}

func openNetworkSettings() error {
	return exec.Command("explorer.exe", "ms-settings:network-status").Start()
}
