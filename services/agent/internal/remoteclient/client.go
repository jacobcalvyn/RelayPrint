package remoteclient

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/securetransport"
)

func For(device model.Device, override *http.Client, timeout time.Duration) *http.Client {
	if override != nil {
		client := *override
		client.Timeout = timeout
		if client.CheckRedirect == nil {
			client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
		}
		return &client
	}
	return securetransport.Client(device.PublicKey, device.Fingerprint, timeout)
}

func HostEndpoint(address, endpointPath string) (string, error) {
	target, err := url.Parse(address)
	if err != nil || target.Scheme != "https" || target.Host == "" || target.User != nil || target.Opaque != "" || target.RawPath != "" || (target.Path != "" && target.Path != "/") || target.ForceQuery || target.RawQuery != "" || target.Fragment != "" || !strings.HasPrefix(endpointPath, "/") {
		return "", errors.New("host has an invalid saved network address")
	}
	return "https://" + target.Host + endpointPath, nil
}

func PrinterEndpoint(printer model.Printer, suffix string) (string, string, error) {
	if printer.RemoteToken == "" || len(printer.RemoteToken) > 512 {
		return "", "", errors.New("invalid remote printer capability")
	}
	endpoint, err := HostEndpoint(printer.Address, "/v1/public/printers/"+url.PathEscape(printer.ID)+suffix)
	if err != nil {
		return "", "", errors.New("invalid remote printer host")
	}
	return endpoint, printer.RemoteToken, nil
}
