//go:build windows

package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/store"
)

const (
	windowsPrintBridgeURL   = "RELAYPRINT_WINDOWS_PRINT_BRIDGE_URL"
	windowsPrintBridgeToken = "RELAYPRINT_WINDOWS_PRINT_BRIDGE_TOKEN"
)

type windowsSystem struct{}

type windowsPrinter struct {
	Name                 string         `json:"Name"`
	PrinterStatus        int            `json:"PrinterStatus"`
	Media                []windowsMedia `json:"Media"`
	DefaultMediaName     string         `json:"DefaultMediaName"`
	Color                bool           `json:"Color"`
	DefaultColor         bool           `json:"DefaultColor"`
	Duplex               bool           `json:"Duplex"`
	DefaultDuplex        string         `json:"DefaultDuplex"`
	ResolutionsDPI       []int          `json:"ResolutionsDpi"`
	DefaultResolutionDPI int            `json:"DefaultResolutionDpi"`
}

type windowsMedia struct {
	Name          string `json:"Name"`
	WidthMicrons  int    `json:"WidthMicrons"`
	HeightMicrons int    `json:"HeightMicrons"`
}

type printBridgeRequest struct {
	PrinterName string            `json:"printerName"`
	FilePath    string            `json:"filePath"`
	Copies      int               `json:"copies"`
	Ticket      model.PrintTicket `json:"ticket"`
}

type printBridgeResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

type windowsPrinterInstallResult struct {
	OK       bool   `json:"ok"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Category string `json:"category"`
	ErrorID  string `json:"errorId"`
}

func newSystem() System { return windowsSystem{} }

func runPowerShell(script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return out, errors.New("PowerShell command timed out")
	}
	return out, err
}

func psLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func (windowsSystem) ListPrinters(deviceID string) ([]model.Printer, error) {
	script := `Add-Type -AssemblyName System.Drawing; $items = @(Get-CimInstance Win32_Printer | Where-Object { ` +
		powershellNonRelayPrintQueueFilter("$_.Name") +
		` } | ForEach-Object { $printer = $_; $settings = New-Object System.Drawing.Printing.PrinterSettings; $settings.PrinterName = $printer.Name; $media = @(); $resolutions = @(); $defaultMedia = ''; $defaultColor = $false; $defaultDuplex = 'Simplex'; $defaultResolution = 0; if ($settings.IsValid) { $media = @($settings.PaperSizes | Select-Object -First 128 | ForEach-Object { @{ Name = [string]$_.PaperName; WidthMicrons = [int]($_.Width * 254); HeightMicrons = [int]($_.Height * 254) } }); $resolutions = @($settings.PrinterResolutions | Where-Object { $_.X -gt 0 -and $_.X -eq $_.Y } | ForEach-Object { [int]$_.X } | Select-Object -Unique -First 32); $defaults = $settings.DefaultPageSettings; if ($null -ne $defaults.PaperSize) { $defaultMedia = [string]$defaults.PaperSize.PaperName }; $defaultColor = [bool]$defaults.Color; if ($null -ne $defaults.PrinterResolution -and $defaults.PrinterResolution.X -gt 0 -and $defaults.PrinterResolution.X -eq $defaults.PrinterResolution.Y) { $defaultResolution = [int]$defaults.PrinterResolution.X }; $defaultDuplex = [string]$settings.Duplex }; @{ Name = [string]$printer.Name; PrinterStatus = [int]$printer.PrinterStatus; Media = $media; DefaultMediaName = $defaultMedia; Color = [bool]$settings.SupportsColor; DefaultColor = $defaultColor; Duplex = [bool]$settings.CanDuplex; DefaultDuplex = $defaultDuplex; ResolutionsDpi = $resolutions; DefaultResolutionDpi = $defaultResolution } }); $items | ConvertTo-Json -Depth 5 -Compress`
	out, err := runPowerShell(script)
	if err != nil {
		return nil, fmt.Errorf("enumerate printers: %s", strings.TrimSpace(string(out)))
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" || trimmed == "null" {
		return []model.Printer{}, nil
	}
	var printers []windowsPrinter
	if strings.HasPrefix(trimmed, "{") {
		var single windowsPrinter
		if err := json.Unmarshal(out, &single); err != nil {
			return nil, err
		}
		printers = []windowsPrinter{single}
	} else if err := json.Unmarshal(out, &printers); err != nil {
		return nil, err
	}
	items := make([]model.Printer, 0, len(printers))
	for _, printer := range printers {
		if isRelayPrintQueue(printer.Name) {
			continue
		}
		status := "ready"
		if printer.PrinterStatus == 7 {
			status = "offline"
		}
		items = append(items, model.Printer{
			ID:           store.StablePrinterID(deviceID, printer.Name),
			SystemName:   printer.Name,
			DisplayName:  printer.Name,
			Status:       status,
			Capabilities: []string{"System driver"},
			PrintProfile: windowsPrinterProfile(printer),
		})
	}
	store.SortPrinters(items)
	return items, nil
}

func windowsPrinterProfile(printer windowsPrinter) model.PrinterPrintProfile {
	profile := model.PrinterPrintProfile{}
	defaultMedia := model.MediaSize{}
	for _, candidate := range printer.Media {
		media, ok := canonicalMediaSize(candidate.Name, candidate.WidthMicrons, candidate.HeightMicrons)
		if !ok || hasMediaDimensions(profile.Media, media) {
			continue
		}
		profile.Media = append(profile.Media, media)
		if strings.EqualFold(candidate.Name, printer.DefaultMediaName) {
			defaultMedia = media
		}
	}
	if defaultMedia.Name != "" {
		profile.DefaultMedia = defaultMedia.Name
	}
	profile.DefaultColorMode = "monochrome"
	if printer.Color && printer.DefaultColor {
		profile.DefaultColorMode = "color"
	}
	// Electron forwards a rendered PDF to the Windows driver. Vendor drivers
	// have produced invalid (including solid-black) output when Chromium
	// overrides color, duplex, or DPI. Advertise only the physical queue's
	// current defaults for these settings and let that queue apply them.
	profile.ColorModes = []string{profile.DefaultColorMode}
	profile.DefaultSides = "one-sided"
	if printer.Duplex {
		switch strings.ToLower(printer.DefaultDuplex) {
		case "vertical", "two-sided-long-edge", "longedge":
			profile.DefaultSides = "two-sided-long-edge"
		case "horizontal", "two-sided-short-edge", "shortedge":
			profile.DefaultSides = "two-sided-short-edge"
		}
	}
	profile.Sides = []string{profile.DefaultSides}
	if printer.DefaultResolutionDPI >= 72 && printer.DefaultResolutionDPI <= 2400 {
		profile.DefaultResolutionDPI = printer.DefaultResolutionDPI
		profile.ResolutionsDPI = []int{printer.DefaultResolutionDPI}
	}
	return profile
}

func (windowsSystem) RemoveRemote(systemName string) error {
	if !isRelayPrintQueue(systemName) {
		return errors.New("refusing to remove a printer not installed by RelayPrint")
	}
	script := `Get-Printer -Name ` + psLiteral(systemName) + ` -ErrorAction Stop | Remove-Printer -ErrorAction Stop`
	out, err := runPowerShell(script)
	if err != nil {
		return fmt.Errorf("remove remote printer: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (windowsSystem) IsInstalled(systemName string) (bool, error) {
	if systemName == "" {
		return false, nil
	}
	script := `$printer = Get-Printer -Name ` + psLiteral(systemName) + ` -ErrorAction SilentlyContinue; if ($null -ne $printer) { [Console]::Out.Write('true') } else { [Console]::Out.Write('false') }`
	out, err := runPowerShell(script)
	if err != nil {
		return false, fmt.Errorf("query installed printer: %s", strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

func (windowsSystem) OpenPrinterSettings() error {
	out, err := runPowerShell(`Start-Process 'ms-settings:printers'`)
	if err != nil {
		return fmt.Errorf("open printer settings: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (windowsSystem) InstallRemote(displayName, ippURI string) (string, error) {
	name := windowsRemoteQueueName(displayName, ippURI)
	script := `$ErrorActionPreference = 'Stop'; ` +
		`function Complete([bool]$ok, [string]$code, [string]$message, [string]$category, [string]$errorId) { ` +
		`[Console]::Out.Write((@{ ok=$ok; code=$code; message=$message; category=$category; errorId=$errorId } | ConvertTo-Json -Compress)); if ($ok) { exit 0 } else { exit 1 } }; ` +
		`$name = ` + psLiteral(name) + `; $uri = ` + psLiteral(ippURI) + `; try { ` +
		`$spooler = Get-Service -Name Spooler -ErrorAction Stop; if ($spooler.Status -ne 'Running') { Complete $false 'spooler_unavailable' 'Print Spooler is not running' '' '' }; ` +
		`$command = Get-Command Add-Printer -ErrorAction Stop; if (-not $command.Parameters.ContainsKey('IppURL')) { Complete $false 'windows_ipp_unavailable' 'Add-Printer does not support IppURL' '' '' }; ` +
		`$existing = Get-Printer -Name $name -ErrorAction SilentlyContinue; if ($null -ne $existing) { Complete $true '' 'Printer already exists' '' '' }; ` +
		`Add-Printer -Name $name -IppURL $uri -ErrorAction Stop; $installed = Get-Printer -Name $name -ErrorAction SilentlyContinue; ` +
		`if ($null -eq $installed) { Complete $false 'queue_verification_failed' 'Get-Printer did not return the new queue' '' '' }; Complete $true '' 'Printer installed' '' '' ` +
		`} catch { $category = [string]$_.CategoryInfo.Category; $id = [string]$_.FullyQualifiedErrorId; $code = 'windows_ipp_install_failed'; ` +
		`if ($category -eq 'PermissionDenied' -or $_.Exception -is [System.UnauthorizedAccessException]) { $code = 'access_denied' } ` +
		`elseif ($category -eq 'InvalidArgument') { $code = 'invalid_ipp_uri' }; Complete $false $code $_.Exception.Message $category $id }`
	out, err := runPowerShell(script)
	var result windowsPrinterInstallResult
	if decodeErr := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &result); decodeErr != nil {
		cleanupWindowsRemoteQueue(name)
		if err == nil {
			return "", NewInstallError("queue_verification_failed", "PowerShell returned an invalid success response")
		}
		return "", NewInstallError("windows_ipp_install_failed", strings.TrimSpace(string(out))+" "+err.Error())
	}
	if err != nil || !result.OK {
		cleanupWindowsRemoteQueue(name)
		detail := strings.TrimSpace(strings.Join([]string{result.Message, result.Category, result.ErrorID}, " "))
		return "", NewInstallError(result.Code, detail)
	}
	return name, nil
}

func cleanupWindowsRemoteQueue(name string) {
	script := `$printer = Get-Printer -Name ` + psLiteral(name) + ` -ErrorAction SilentlyContinue; if ($null -ne $printer) { $printer | Remove-Printer -ErrorAction SilentlyContinue }`
	_, _ = runPowerShell(script)
}

func (windowsSystem) ReconfigureRemote(systemName, displayName, previousIPPURI, ippURI string) error {
	if !isRelayPrintQueue(systemName) {
		return errors.New("refusing to update a printer not installed by RelayPrint")
	}
	script := `$name = ` + psLiteral(systemName) + `; $description = ` + psLiteral(remoteQueueDescription(displayName)) + `; $oldUri = ` + psLiteral(previousIPPURI) + `; $newUri = ` + psLiteral(ippURI) + `; ` +
		`if ($oldUri -eq $newUri) { Set-Printer -Name $name -Comment $description -ErrorAction Stop } else { ` +
		`Get-Printer -Name $name -ErrorAction Stop | Remove-Printer -ErrorAction Stop; ` +
		`try { Add-Printer -Name $name -IppURL $newUri -ErrorAction Stop; Set-Printer -Name $name -Comment $description -ErrorAction Stop } ` +
		`catch { $failure = $_.Exception.Message; if ($oldUri) { try { Add-Printer -Name $name -IppURL $oldUri -ErrorAction Stop } catch {} }; throw $failure } }`
	out, err := runPowerShell(script)
	if err != nil {
		return fmt.Errorf("reconfigure remote printer: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (windowsSystem) Print(systemName, filePath string, copies int, ticket model.PrintTicket) (string, error) {
	if copies != 1 {
		return "", errors.New("Windows printing currently supports one copy per submitted job")
	}
	if !strings.EqualFold(filepath.Ext(filePath), ".pdf") {
		return "", errors.New("Windows host accepts PDF print jobs only")
	}
	bridgeURL := strings.TrimSpace(os.Getenv(windowsPrintBridgeURL))
	bridgeToken := strings.TrimSpace(os.Getenv(windowsPrintBridgeToken))
	if bridgeURL == "" || bridgeToken == "" {
		return "", errors.New("Windows PDF print bridge is unavailable; restart RelayPrint")
	}

	before, err := windowsSpoolerJobIDs(systemName)
	if err != nil {
		return "", fmt.Errorf("snapshot Windows print queue: %w", err)
	}
	detectorContext, stopDetector := context.WithCancel(context.Background())
	defer stopDetector()
	nativeJob := make(chan uint32, 1)
	go detectNewWindowsPrintJob(detectorContext, systemName, before, nativeJob)

	payload, err := json.Marshal(printBridgeRequest{PrinterName: systemName, FilePath: filePath, Copies: copies, Ticket: ticket})
	if err != nil {
		return "", err
	}
	request, err := http.NewRequest(http.MethodPost, bridgeURL+"/print", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+bridgeToken)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)
	if err != nil {
		return "", fmt.Errorf("render PDF for Windows printer: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 64*1024))
	if err != nil {
		return "", fmt.Errorf("read print bridge response: %w", err)
	}
	var result printBridgeResponse
	_ = json.Unmarshal(body, &result)
	if response.StatusCode != http.StatusOK || !result.OK {
		message := strings.TrimSpace(result.Error)
		if message == "" {
			message = fmt.Sprintf("print bridge failed with status %d", response.StatusCode)
		}
		return "", errors.New(message)
	}

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case jobID := <-nativeJob:
		return strconv.FormatUint(uint64(jobID), 10), nil
	case <-timer.C:
		return "", errors.New("Windows accepted the rendered PDF but no native spooler job was detected")
	}
}

func detectNewWindowsPrintJob(ctx context.Context, systemName string, before map[uint32]bool, result chan<- uint32) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, err := windowsSpoolerJobIDs(systemName)
		if err == nil {
			for jobID := range current {
				if !before[jobID] {
					select {
					case result <- jobID:
					default:
					}
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (windowsSystem) JobStatus(systemName, nativeJobID string) (JobState, error) {
	jobID, err := strconv.Atoi(nativeJobID)
	if err != nil || jobID < 1 {
		return JobState{}, errors.New("invalid native Windows print job id")
	}
	return windowsSpoolerJobState(systemName, uint32(jobID))
}

func (windowsSystem) Cancel(systemName, nativeJobID string) error {
	jobID, err := strconv.Atoi(nativeJobID)
	if err != nil || jobID < 1 {
		return errors.New("invalid native Windows print job id")
	}
	return cancelWindowsSpoolerJob(systemName, uint32(jobID))
}
