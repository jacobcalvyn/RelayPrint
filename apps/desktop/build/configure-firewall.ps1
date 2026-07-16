param(
    [Parameter(Mandatory = $true)]
    [ValidateSet("Install", "Uninstall")]
    [string]$Action,

    [Parameter(Mandatory = $true)]
    [string]$ProgramPath,

    [Parameter(Mandatory = $true)]
    [string]$LogPath
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$ruleDefinitions = @(
    @{
        Name = "RelayPrint-Agent-TCP"
        DisplayName = "RelayPrint Agent TCP"
        Protocol = "TCP"
    },
    @{
        Name = "RelayPrint-Agent-UDP"
        DisplayName = "RelayPrint Agent UDP"
        Protocol = "UDP"
    }
)

function Write-InstallerLog {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Level,

        [Parameter(Mandatory = $true)]
        [string]$Message
    )

    try {
        $logDirectory = Split-Path -Parent $LogPath
        if (-not (Test-Path -LiteralPath $logDirectory -PathType Container)) {
            New-Item -ItemType Directory -Path $logDirectory -Force | Out-Null
        }
        $singleLine = $Message -replace "[\r\n]+", " "
        $timestamp = [DateTimeOffset]::Now.ToString("o")
        Add-Content -LiteralPath $LogPath -Value "$timestamp level=$Level action=$Action message=$singleLine" -Encoding UTF8
    }
    catch {
        [Console]::Error.WriteLine("RelayPrint could not write the installer log: $($_.Exception.Message)")
    }
}

function Remove-RelayPrintFirewallRules {
    foreach ($definition in $ruleDefinitions) {
        @(Get-NetFirewallRule -Name $definition.Name -ErrorAction SilentlyContinue) |
            Remove-NetFirewallRule -ErrorAction Stop

        @(Get-NetFirewallRule -DisplayName $definition.DisplayName -ErrorAction SilentlyContinue) |
            Remove-NetFirewallRule -ErrorAction Stop
    }
}

try {
    Write-InstallerLog -Level "INFO" -Message "Starting firewall configuration for program=$ProgramPath"
    Remove-RelayPrintFirewallRules

    if ($Action -eq "Uninstall") {
        Write-InstallerLog -Level "INFO" -Message "Removed RelayPrint firewall rules"
        [Console]::Out.WriteLine("RelayPrint firewall rules removed")
        exit 0
    }

    if (-not (Test-Path -LiteralPath $ProgramPath -PathType Leaf)) {
        throw "Agent executable was not found at $ProgramPath"
    }

    $resolvedProgramPath = (Resolve-Path -LiteralPath $ProgramPath).Path
    foreach ($definition in $ruleDefinitions) {
        New-NetFirewallRule `
            -Name $definition.Name `
            -DisplayName $definition.DisplayName `
            -Description "Allows authorized RelayPrint peers on the local subnet." `
            -Group "RelayPrint" `
            -Enabled True `
            -Profile Any `
            -Direction Inbound `
            -Action Allow `
            -RemoteAddress LocalSubnet `
            -Protocol $definition.Protocol `
            -Program $resolvedProgramPath | Out-Null
    }

    $activeRules = @(
        foreach ($definition in $ruleDefinitions) {
            Get-NetFirewallRule -PolicyStore ActiveStore -Name $definition.Name -ErrorAction Stop
        }
    )
    if ($activeRules.Count -ne $ruleDefinitions.Count) {
        throw "Expected $($ruleDefinitions.Count) active rules, found $($activeRules.Count)"
    }

    foreach ($rule in $activeRules) {
        if ($rule.Enabled -ne "True" -or $rule.Direction -ne "Inbound" -or $rule.Action -ne "Allow") {
            throw "Firewall rule $($rule.Name) is not enabled as an inbound allow rule"
        }

        if (-not [string]::Equals([string]$rule.Profile, "Any", [StringComparison]::OrdinalIgnoreCase)) {
            throw "Firewall rule $($rule.Name) does not cover the active Windows network profile"
        }

        $applicationFilter = $rule | Get-NetFirewallApplicationFilter -ErrorAction Stop
        if (-not [string]::Equals($applicationFilter.Program, $resolvedProgramPath, [StringComparison]::OrdinalIgnoreCase)) {
            throw "Firewall rule $($rule.Name) targets an unexpected executable"
        }

        $addressFilter = $rule | Get-NetFirewallAddressFilter -ErrorAction Stop
        if (@($addressFilter.RemoteAddress) -notcontains "LocalSubnet") {
            throw "Firewall rule $($rule.Name) is not limited to LocalSubnet"
        }
    }

    Write-InstallerLog -Level "INFO" -Message "Created and verified LocalSubnet firewall rules for all Windows network profiles for program=$resolvedProgramPath"
    [Console]::Out.WriteLine("RelayPrint firewall rules created and verified")
    exit 0
}
catch {
    $errorMessage = $_.Exception.Message
    Write-InstallerLog -Level "ERROR" -Message $errorMessage
    [Console]::Error.WriteLine("RelayPrint firewall configuration failed: $errorMessage")
    exit 1
}
