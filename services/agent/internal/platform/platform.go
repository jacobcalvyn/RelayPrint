package platform

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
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
	Print(systemName, filePath string, copies int, ticket model.PrintTicket) (string, error)
	JobStatus(systemName, nativeJobID string) (JobState, error)
	Cancel(systemName, nativeJobID string) error
}

type JobState struct {
	Status       string
	Active       bool
	ErrorMessage string
}

func New() System { return newSystem() }

func cupsPrintArguments(systemName, filePath string, copies int, ticket model.PrintTicket) []string {
	if copies < 1 {
		copies = 1
	}
	args := []string{"-d", systemName, "-n", strconv.Itoa(copies)}
	addOption := func(value string) {
		if value != "" {
			args = append(args, "-o", value)
		}
	}
	media := ticket.MediaName
	if media == "" && ticket.WidthMicrons > 0 && ticket.HeightMicrons > 0 {
		widthMM := strconv.FormatFloat(float64(ticket.WidthMicrons)/1000, 'f', -1, 64)
		heightMM := strconv.FormatFloat(float64(ticket.HeightMicrons)/1000, 'f', -1, 64)
		media = "Custom." + widthMM + "x" + heightMM + "mm"
	}
	addOption(optionValue("media", media))
	if ticket.Orientation == 3 || ticket.Orientation == 4 {
		addOption(optionValue("orientation-requested", strconv.Itoa(ticket.Orientation)))
	}
	addOption(optionValue("sides", ticket.Sides))
	addOption(optionValue("print-color-mode", ticket.ColorMode))
	if ticket.Quality >= 3 && ticket.Quality <= 5 {
		addOption(optionValue("print-quality", strconv.Itoa(ticket.Quality)))
	}
	if ticket.ResolutionDPI > 0 {
		addOption(optionValue("printer-resolution", strconv.Itoa(ticket.ResolutionDPI)+"dpi"))
	}
	return append(args, "--", filePath)
}

func optionValue(name, value string) string {
	if value == "" {
		return ""
	}
	return name + "=" + value
}

func cupsPrinterProfile(systemName string) model.PrinterPrintProfile {
	out, err := execCommand("lpoptions", "-p", systemName, "-l")
	if err != nil {
		return model.PrinterPrintProfile{}
	}
	return parseCUPSPrinterProfile(string(out))
}

var execCommand = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

func parseCUPSPrinterProfile(output string) model.PrinterPrintProfile {
	profile := model.PrinterPrintProfile{}
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(strings.SplitN(parts[0], "/", 2)[0]))
		for _, raw := range strings.Fields(parts[1]) {
			isDefault := strings.HasPrefix(raw, "*")
			value := strings.TrimPrefix(raw, "*")
			switch {
			case key == "pagesize" || key == "media":
				media, ok := mediaSizeFromDriverName(value)
				if !ok || hasMediaDimensions(profile.Media, media) {
					continue
				}
				profile.Media = append(profile.Media, media)
				if isDefault {
					profile.DefaultMedia = media.Name
				}
			case key == "colormodel" || key == "coloroption" || key == "print-color-mode":
				mode := cupsColorMode(value)
				if mode != "" && !containsOption(profile.ColorModes, mode) {
					profile.ColorModes = append(profile.ColorModes, mode)
				}
				if isDefault && mode != "" {
					profile.DefaultColorMode = mode
				}
			case key == "duplex" || key == "sides":
				sides := cupsSides(value)
				if sides != "" && !containsOption(profile.Sides, sides) {
					profile.Sides = append(profile.Sides, sides)
				}
				if isDefault && sides != "" {
					profile.DefaultSides = sides
				}
			case strings.Contains(key, "resolution"):
				if dpi := parseDPI(value); dpi >= 72 && dpi <= 2400 && !containsResolution(profile.ResolutionsDPI, dpi) {
					profile.ResolutionsDPI = append(profile.ResolutionsDPI, dpi)
					if isDefault {
						profile.DefaultResolutionDPI = dpi
					}
				}
			}
		}
	}
	return profile
}

func canonicalMediaSize(_ string, widthMicrons, heightMicrons int) (model.MediaSize, bool) {
	if widthMicrons < 10000 || widthMicrons > 2000000 || heightMicrons < 10000 || heightMicrons > 2000000 {
		return model.MediaSize{}, false
	}
	if widthMicrons > heightMicrons {
		widthMicrons, heightMicrons = heightMicrons, widthMicrons
	}
	known := []model.MediaSize{
		{Name: "iso_a3_297x420mm", WidthMicrons: 297000, HeightMicrons: 420000},
		{Name: "iso_a4_210x297mm", WidthMicrons: 210000, HeightMicrons: 297000},
		{Name: "iso_a5_148x210mm", WidthMicrons: 148000, HeightMicrons: 210000},
		{Name: "na_letter_8.5x11in", WidthMicrons: 215900, HeightMicrons: 279400},
		{Name: "na_legal_8.5x14in", WidthMicrons: 215900, HeightMicrons: 355600},
		{Name: "na_index-4x6_4x6in", WidthMicrons: 101600, HeightMicrons: 152400},
		{Name: "om_100x150mm_100x150mm", WidthMicrons: 100000, HeightMicrons: 150000},
	}
	for _, media := range known {
		if absInt(widthMicrons-media.WidthMicrons) <= 1000 && absInt(heightMicrons-media.HeightMicrons) <= 1000 {
			return media, true
		}
	}
	name := "custom_" + strconv.Itoa(widthMicrons) + "x" + strconv.Itoa(heightMicrons) + "um"
	return model.MediaSize{Name: name, WidthMicrons: widthMicrons, HeightMicrons: heightMicrons}, true
}

func mediaSizeFromDriverName(value string) (model.MediaSize, bool) {
	key := strings.ToLower(strings.TrimSpace(value))
	aliases := map[string]model.MediaSize{
		"a3":        {Name: "iso_a3_297x420mm", WidthMicrons: 297000, HeightMicrons: 420000},
		"a4":        {Name: "iso_a4_210x297mm", WidthMicrons: 210000, HeightMicrons: 297000},
		"a5":        {Name: "iso_a5_148x210mm", WidthMicrons: 148000, HeightMicrons: 210000},
		"letter":    {Name: "na_letter_8.5x11in", WidthMicrons: 215900, HeightMicrons: 279400},
		"legal":     {Name: "na_legal_8.5x14in", WidthMicrons: 215900, HeightMicrons: 355600},
		"4x6":       {Name: "na_index-4x6_4x6in", WidthMicrons: 101600, HeightMicrons: 152400},
		"100x150mm": {Name: "om_100x150mm_100x150mm", WidthMicrons: 100000, HeightMicrons: 150000},
	}
	if media, ok := aliases[key]; ok {
		return media, true
	}
	var width, height float64
	if _, err := fmt.Sscanf(key, "custom.%fx%fmm", &width, &height); err == nil {
		return canonicalMediaSize(value, int(width*1000), int(height*1000))
	}
	var widthPoints, heightPoints int
	if _, err := fmt.Sscanf(key, "w%dh%d", &widthPoints, &heightPoints); err == nil {
		return canonicalMediaSize(value, int(float64(widthPoints)*25400/72), int(float64(heightPoints)*25400/72))
	}
	return model.MediaSize{}, false
}

func cupsColorMode(value string) string {
	lower := strings.ToLower(value)
	if strings.Contains(lower, "gray") || strings.Contains(lower, "grey") || strings.Contains(lower, "mono") || strings.Contains(lower, "black") {
		return "monochrome"
	}
	if strings.Contains(lower, "rgb") || strings.Contains(lower, "cmy") || strings.Contains(lower, "color") || strings.Contains(lower, "colour") {
		return "color"
	}
	return ""
}

func cupsSides(value string) string {
	lower := strings.ToLower(value)
	switch {
	case lower == "none" || lower == "off" || lower == "one-sided" || lower == "simplex":
		return "one-sided"
	case strings.Contains(lower, "notumble") || strings.Contains(lower, "long-edge"):
		return "two-sided-long-edge"
	case strings.Contains(lower, "tumble") || strings.Contains(lower, "short-edge"):
		return "two-sided-short-edge"
	default:
		return ""
	}
}

func parseDPI(value string) int {
	lower := strings.ToLower(value)
	index := strings.Index(lower, "dpi")
	if index < 1 {
		return 0
	}
	prefix := lower[:index]
	if separator := strings.IndexAny(prefix, "xX"); separator >= 0 {
		prefix = prefix[:separator]
	}
	dpi, _ := strconv.Atoi(strings.TrimSpace(prefix))
	return dpi
}

func hasMediaDimensions(values []model.MediaSize, expected model.MediaSize) bool {
	for _, value := range values {
		if value.WidthMicrons == expected.WidthMicrons && value.HeightMicrons == expected.HeightMicrons {
			return true
		}
	}
	return false
}

func containsOption(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func containsResolution(values []int, expected int) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func isRelayPrintQueue(name string) bool {
	return strings.HasPrefix(name, "RelayPrint_") || strings.HasPrefix(name, "RelayPrint - ")
}

func powershellNonRelayPrintQueueFilter(value string) string {
	return "(-not ([string]" + value + ").StartsWith('RelayPrint_') -and -not ([string]" + value + ").StartsWith('RelayPrint - '))"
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
