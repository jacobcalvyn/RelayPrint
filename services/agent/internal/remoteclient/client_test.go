package remoteclient

import (
	"testing"

	"relayprint/services/agent/internal/model"
)

func TestHostEndpointRequiresPinnedHTTPSShape(t *testing.T) {
	got, err := HostEndpoint("https://192.168.1.4:53843", "/v1/public/catalog")
	if err != nil || got != "https://192.168.1.4:53843/v1/public/catalog" {
		t.Fatalf("unexpected endpoint: %q %v", got, err)
	}
	for _, address := range []string{"http://192.168.1.4:53843", "https://user@192.168.1.4:53843", "https://192.168.1.4:53843/path", "https://192.168.1.4:53843?next=x"} {
		if _, err := HostEndpoint(address, "/v1/public/catalog"); err == nil {
			t.Fatalf("unsafe host address was accepted: %q", address)
		}
	}
}

func TestPrinterEndpointKeepsCapabilityOutOfURL(t *testing.T) {
	endpoint, token, err := PrinterEndpoint(model.Printer{ID: "printer one", Address: "https://192.168.1.4:53843", RemoteToken: "secret-token"}, "/queue")
	if err != nil || endpoint != "https://192.168.1.4:53843/v1/public/printers/printer%20one/queue" || token != "secret-token" {
		t.Fatalf("unexpected printer endpoint: %q %q %v", endpoint, token, err)
	}
}
