package platform

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"strings"

	"relayprint/services/agent/internal/model"
)

type InstallError struct {
	Code       string
	Message    string
	Diagnostic string
}

func (e *InstallError) Error() string { return e.Message }

func NewInstallError(code, diagnostic string) *InstallError {
	messages := map[string]string{
		"spooler_unavailable":        "Windows Print Spooler is not running. Start it and try again.",
		"windows_ipp_unavailable":    "This Windows installation does not support driverless IPP printer installation.",
		"access_denied":              "Windows blocked printer installation. Check printer permissions and try again.",
		"invalid_ipp_uri":            "Windows rejected the RelayPrint printer address. Update both computers and pair again.",
		"queue_verification_failed":  "Windows created the printer but RelayPrint could not verify it.",
		"windows_ipp_install_failed": "Windows could not install the printer. Open Printers & scanners and try again.",
	}
	message, ok := messages[code]
	if !ok {
		code = "windows_ipp_install_failed"
		message = messages[code]
	}
	return &InstallError{Code: code, Message: message, Diagnostic: sanitizeDiagnostic(diagnostic)}
}

func sanitizeDiagnostic(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	if len(value) > 500 {
		value = value[:500]
	}
	return value
}

type System interface {
	ListPrinters(deviceID string) ([]model.Printer, error)
	InstallRemote(displayName, ippURI string) (string, error)
	ReconfigureRemote(systemName, displayName, previousIPPURI, ippURI string) error
	RemoveRemote(systemName string) error
	IsInstalled(systemName string) (bool, error)
	OpenPrinterSettings() error
	Print(systemName, filePath string, copies int) (string, error)
	JobStatus(systemName, nativeJobID string) (JobState, error)
	Cancel(systemName, nativeJobID string) error
}

type JobState struct {
	Status       string
	Active       bool
	ErrorMessage string
}

func New() System { return newSystem() }

func isRelayPrintQueue(name string) bool {
	return strings.HasPrefix(name, "RelayPrint_") || strings.HasPrefix(name, "RelayPrint - ")
}

func parseCUPSRequestID(output string) string {
	const marker = "request id is "
	index := strings.Index(output, marker)
	if index < 0 {
		return ""
	}
	remainder := strings.TrimSpace(output[index+len(marker):])
	if fields := strings.Fields(remainder); len(fields) > 0 {
		return fields[0]
	}
	return ""
}

func remoteQueueName(displayName, ippURI string) string {
	var normalized strings.Builder
	lastUnderscore := false
	for _, char := range displayName {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') {
			normalized.WriteRune(char)
			lastUnderscore = false
		} else if normalized.Len() > 0 && !lastUnderscore {
			normalized.WriteByte('_')
			lastUnderscore = true
		}
		if normalized.Len() >= 36 {
			break
		}
	}
	name := strings.Trim(normalized.String(), "_")
	if name == "" {
		name = "Printer"
	}
	return fmt.Sprintf("RelayPrint_%s_%s", name, remoteQueueDigest(ippURI))
}

func windowsRemoteQueueName(displayName, ippURI string) string {
	const prefix = "RelayPrint - "
	suffix := " - " + remoteQueueDigest(ippURI)
	display := []rune(remoteQueueDescription(displayName))
	limit := 63 - len([]rune(prefix)) - len([]rune(suffix))
	if len(display) > limit {
		display = display[:limit-1]
		display = append(display, '…')
	}
	return prefix + string(display) + suffix
}

func remoteQueueDigest(ippURI string) string {
	digest := sha256.Sum256([]byte(remoteQueueIdentity(ippURI)))
	return fmt.Sprintf("%x", digest[:3])
}

func remoteQueueIdentity(ippURI string) string {
	parsed, err := url.Parse(ippURI)
	if err != nil {
		return ippURI
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) >= 2 && parts[0] == "ipp" {
		return "printer/" + parts[1]
	}
	return ippURI
}

func remoteQueueDescription(displayName string) string {
	value := strings.TrimSpace(displayName)
	if value == "" {
		value = "Printer"
	}
	runes := []rune(value)
	if len(runes) <= 63 {
		return value
	}
	return strings.TrimSpace(string(runes[:62])) + "…"
}
