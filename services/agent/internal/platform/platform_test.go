package platform

import (
	"strings"
	"testing"
)

func TestParseCUPSRequestID(t *testing.T) {
	output := "request id is Canon_G3010-42 (1 file(s))\n"
	if got := parseCUPSRequestID(output); got != "Canon_G3010-42" {
		t.Fatalf("unexpected CUPS job id: %q", got)
	}
}

func TestRelayPrintQueueOwnershipPrefix(t *testing.T) {
	if !isRelayPrintQueue("RelayPrint_Office_a1b2c3") {
		t.Fatal("RelayPrint queue was not recognized")
	}
	if !isRelayPrintQueue("RelayPrint - Office - a1b2c3") {
		t.Fatal("readable Windows RelayPrint queue was not recognized")
	}
	if isRelayPrintQueue("Office_Printer") {
		t.Fatal("native printer must not be treated as RelayPrint-owned")
	}
}

func TestWindowsRemoteQueueNameIsReadableAndBounded(t *testing.T) {
	got := windowsRemoteQueueName(strings.Repeat("Zebra ZD220 ", 10), "ipp://192.168.1.10:53843/ipp/zebra/token")
	if len([]rune(got)) > 63 || !strings.HasPrefix(got, "RelayPrint - Zebra") || strings.Contains(got, "Shared by") {
		t.Fatalf("unexpected Windows remote queue name: %q", got)
	}
}

func TestRemoteQueueNameIsStableWhenGrantRotates(t *testing.T) {
	first := remoteQueueName("Canon G2030 series", "ipp://192.168.1.10:53843/ipp/printer_1/old-token")
	second := remoteQueueName("Canon G2030 series", "ipp://192.168.1.10:53843/ipp/printer_1/new-token")
	if first != second {
		t.Fatalf("grant rotation changed the OS queue identity: %q != %q", first, second)
	}
}

func TestRemoteQueueNameIsStableWhenHostAddressChanges(t *testing.T) {
	first := remoteQueueName("Canon G2030 series", "ipp://192.168.1.10:53843/ipp/printer_1/token")
	second := remoteQueueName("Canon G2030 series", "ipp://192.168.1.55:53843/ipp/printer_1/token")
	if first != second {
		t.Fatalf("DHCP address change changed the OS queue identity: %q != %q", first, second)
	}
}

func TestRemoteQueueDescriptionIsConcise(t *testing.T) {
	got := remoteQueueDescription(strings.Repeat("Printer ", 20))
	if len([]rune(got)) > 63 || !strings.HasSuffix(got, "…") || strings.Contains(got, "Shared by") {
		t.Fatalf("unexpected remote queue description: %q", got)
	}
}

func TestInstallErrorUsesStableUserFacingCodesAndSanitizedDiagnostics(t *testing.T) {
	err := NewInstallError("spooler_unavailable", " line one\r\n line two ")
	if err.Code != "spooler_unavailable" || err.Message == "" || err.Diagnostic != "line one line two" {
		t.Fatalf("unexpected install error: %#v", err)
	}
	unknown := NewInstallError("unexpected", strings.Repeat("x", 600))
	if unknown.Code != "windows_ipp_install_failed" || len(unknown.Diagnostic) != 500 {
		t.Fatalf("unexpected fallback install error: %#v", unknown)
	}
}
