package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OpenPrinting/goipp"

	"relayprint/services/agent/internal/buildinfo"
	"relayprint/services/agent/internal/catalog"
	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/platform"
	"relayprint/services/agent/internal/store"
)

type mockSystem struct {
	installedName      string
	installedURI       string
	removedName        string
	reconfiguredName   string
	reconfiguredOldURI string
	reconfiguredURI    string
	settingsOpen       bool
	installErr         error
	installed          bool
	isInstalledErr     error
}

type handlerTransport struct {
	handler http.Handler
}

func (transport handlerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	transport.handler.ServeHTTP(recorder, request)
	return recorder.Result(), nil
}

func TestSanitizeLogPathRedactsPrinterGrant(t *testing.T) {
	got := sanitizeLogPath("/ipp/printer-1/highly-sensitive-grant")
	if got != "/ipp/printer-1/[redacted]" {
		t.Fatalf("unexpected sanitized path: %q", got)
	}
}

func TestNormalizeManualAddressAllowsOnlyLANLiteralIPs(t *testing.T) {
	address, ip, err := normalizeManualAddress("192.168.1.44")
	if err != nil || address != "https://192.168.1.44:53843" || ip != "192.168.1.44" {
		t.Fatalf("private address was not normalized: address=%q ip=%q err=%v", address, ip, err)
	}
	address, ip, err = normalizeManualAddress("169.254.42.10")
	if err != nil || address != "https://169.254.42.10:53843" || ip != "169.254.42.10" {
		t.Fatalf("IPv4 link-local address was not normalized: address=%q ip=%q err=%v", address, ip, err)
	}
	for _, input := range []string{"8.8.8.8:53843", "127.0.0.1:53843", "169.254.169.254:53843", "192.168.1.44:80", "http://192.168.1.44", "192.168.1.44:53843/path", "relayprint.local:53843"} {
		if _, _, err := normalizeManualAddress(input); err == nil {
			t.Fatalf("unsafe manual address was accepted: %q", input)
		}
	}
}

func TestPairingRejectsMissingPrinterCapability(t *testing.T) {
	server, dataStore, _, _ := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	host := model.Device{
		ID: "host_remote", OwnerName: "Remote", Hostname: "REMOTE-PC", IP: "192.168.1.30", Address: "https://192.168.1.30:53843",
		Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey, Status: "online", Access: "discovered", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := dataStore.UpsertDevice(host); err != nil {
		t.Fatal(err)
	}
	response := pairingResponse{
		Device: host, CatalogToken: "catalog-token", ProtocolVersion: buildinfo.ProtocolVersion,
		Printers: []pairingPrinter{{Printer: model.Printer{ID: "printer_remote", DisplayName: "Office", Status: "ready"}}},
	}
	server.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	})}}
	request := httptest.NewRequest(http.MethodPost, "/v1/devices/host_remote/pair", strings.NewReader(`{"pin":"123456"}`))
	request.Header.Set("Authorization", "Bearer local-test-token")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("cross-host printer capability was accepted: %d %s", recorder.Code, recorder.Body.String())
	}
	stored, err := dataStore.Device(host.ID)
	if err != nil || stored.Access != "discovered" {
		t.Fatalf("rejected pairing changed device trust: %#v %v", stored, err)
	}
	if _, err := dataStore.Printer("printer_remote"); err == nil {
		t.Fatal("rejected printer capability was persisted")
	}
}

func TestPairingRejectsLegacyHTTPAddressBeforeSendingPIN(t *testing.T) {
	server, dataStore, _, _ := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	host := model.Device{
		ID: "host_legacy_http", OwnerName: "Remote", Hostname: "REMOTE-PC", IP: "192.168.1.30", Address: "http://192.168.1.30:53843",
		Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey, Status: "online", Access: "discovered", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := dataStore.UpsertDevice(host); err != nil {
		t.Fatal(err)
	}
	outboundRequest := false
	server.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		outboundRequest = true
		w.WriteHeader(http.StatusBadRequest)
	})}}

	request := httptest.NewRequest(http.MethodPost, "/v1/devices/host_legacy_http/pair", strings.NewReader(`{"pin":"654321"}`))
	request.Header.Set("Authorization", "Bearer local-test-token")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("legacy HTTP pairing returned %d, want %d: %s", recorder.Code, http.StatusBadRequest, recorder.Body.String())
	}
	if outboundRequest {
		t.Fatal("pairing sent the PIN to a legacy HTTP address")
	}
}

func TestPairingWithCurrentPINRestoresBlockedPeer(t *testing.T) {
	server, dataStore, _, _ := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	host := model.Device{
		ID: "host_repaired", OwnerName: "Remote", Hostname: "REMOTE-PC",
		IP: "192.168.1.30", Address: "https://192.168.1.30:53843",
		Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey,
		Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := dataStore.UpsertDevice(host); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetDeviceAccess(host.ID, "blocked"); err != nil {
		t.Fatal(err)
	}
	response := pairingResponse{
		Device: host, CatalogToken: "catalog-token", ProtocolVersion: buildinfo.ProtocolVersion,
		Printers: []pairingPrinter{{
			Printer:         model.Printer{ID: "printer_repaired", DisplayName: "Office", Status: "ready"},
			CapabilityToken: "printer-token",
		}},
	}
	server.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	})}}

	request := httptest.NewRequest(http.MethodPost, "/v1/devices/"+host.ID+"/pair", strings.NewReader(`{"pin":"123456"}`))
	request.Header.Set("Authorization", "Bearer local-test-token")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("re-pairing failed: %d %s", recorder.Code, recorder.Body.String())
	}
	storedHost, err := dataStore.Device(host.ID)
	if err != nil || storedHost.Access != "allowed" {
		t.Fatalf("successful re-pairing did not restore the peer: %#v %v", storedHost, err)
	}
	storedPrinter, err := dataStore.Printer("printer_repaired")
	if err != nil || storedPrinter.RemoteToken != "printer-token" {
		t.Fatalf("successful re-pairing did not persist the catalog: %#v %v", storedPrinter, err)
	}
}

func TestRemoteHostEndpointAllowsOnlyCanonicalHTTPSOrigin(t *testing.T) {
	for _, test := range []struct {
		address string
		want    string
	}{
		{address: "https://192.168.1.30:53843", want: "https://192.168.1.30:53843/v1/public/pair"},
		{address: "https://[fd00::30]:53843/", want: "https://[fd00::30]:53843/v1/public/pair"},
	} {
		got, err := remoteHostEndpoint(test.address, "/v1/public/pair")
		if err != nil || got != test.want {
			t.Fatalf("valid HTTPS origin was rejected: address=%q got=%q err=%v", test.address, got, err)
		}
	}
	for _, address := range []string{
		"http://192.168.1.30:53843",
		"https://user@192.168.1.30:53843",
		"https://192.168.1.30:53843/other",
		"https://192.168.1.30:53843/%2F",
		"https://192.168.1.30:53843?target=other",
		"https://192.168.1.30:53843#fragment",
	} {
		if _, err := remoteHostEndpoint(address, "/v1/public/pair"); err == nil {
			t.Fatalf("unsafe remote origin was accepted: %q", address)
		}
	}
}

func (m *mockSystem) ListPrinters(string) ([]model.Printer, error) { return nil, nil }
func (m *mockSystem) InstallRemote(name, uri string) (string, error) {
	m.installedName = name
	m.installedURI = uri
	if m.installErr != nil {
		return "", m.installErr
	}
	return "RelayPrint_Remote_123456", nil
}
func (m *mockSystem) ReconfigureRemote(name, _ string, previousURI, uri string) error {
	m.reconfiguredName = name
	m.reconfiguredOldURI = previousURI
	m.reconfiguredURI = uri
	return nil
}
func (m *mockSystem) RemoveRemote(name string) error {
	m.removedName = name
	return nil
}
func (m *mockSystem) IsInstalled(string) (bool, error)                             { return m.installed, m.isInstalledErr }
func (m *mockSystem) OpenPrinterSettings() error                                   { m.settingsOpen = true; return nil }
func (m *mockSystem) Print(string, string, int, model.PrintTicket) (string, error) { return "", nil }
func (m *mockSystem) JobStatus(string, string) (platform.JobState, error) {
	return platform.JobState{Status: "completed"}, nil
}
func (m *mockSystem) Cancel(string, string) error { return nil }

func setupServer(t *testing.T) (*Server, *store.Store, model.SelfDevice, *mockSystem) {
	t.Helper()
	dataStore, err := store.Open(filepath.Join(t.TempDir(), "relayprint.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataStore.Close() })
	self, err := dataStore.EnsureSelf("Host Owner", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	system := &mockSystem{installed: true}
	server, err := New(dataStore, system, self, func() error { return nil }, filepath.Join(t.TempDir(), "spool"), false, nil, DefaultIPPProxyPort)
	if err != nil {
		t.Fatal(err)
	}
	return server, dataStore, self, system
}

func allowRemotePrinterPreflight(t *testing.T, server *Server) {
	t.Helper()
	server.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if !strings.HasPrefix(request.URL.Path, "/ipp/") {
			t.Fatalf("preflight used unexpected path: %s", request.URL.Path)
		}
		ippRequest := &goipp.Message{}
		if err := ippRequest.Decode(request.Body); err != nil {
			t.Fatalf("preflight sent invalid IPP: %v", err)
		}
		response := goipp.NewResponse(goipp.DefaultVersion, goipp.StatusOk, ippRequest.RequestID)
		response.Operation = goipp.Attributes{
			goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")),
			goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")),
		}
		w.Header().Set("Content-Type", goipp.ContentType)
		if err := response.Encode(w); err != nil {
			t.Fatal(err)
		}
	})}}
}

func TestDiscoveryScanCanBeTriggeredFromDesktop(t *testing.T) {
	server, _, _, _ := setupServer(t)
	called := false
	server.SetDiscoveryScan(func() { called = true })
	request := httptest.NewRequest(http.MethodPost, "/v1/network/discover", nil)
	recorder := httptest.NewRecorder()
	server.discoverNetwork(recorder, request)
	if recorder.Code != http.StatusOK || !called {
		t.Fatalf("discovery scan was not triggered: status=%d called=%t body=%s", recorder.Code, called, recorder.Body.String())
	}
}

func TestPairedEndpointMovesOnlyAfterSignedIdentityProof(t *testing.T) {
	hostServer, _, hostSelf, _ := setupServer(t)
	clientServer, clientStore, _, _ := setupServer(t)
	stored := model.Device{
		ID: hostSelf.ID, OwnerName: hostSelf.OwnerName, Hostname: hostSelf.Hostname,
		IP: "127.0.0.1", Address: "https://127.0.0.1:53842", Fingerprint: hostSelf.Fingerprint,
		Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := clientStore.UpsertDevice(stored); err != nil {
		t.Fatal(err)
	}
	clientServer.remote = &http.Client{Transport: handlerTransport{handler: hostServer.PublicHandler()}}
	candidate := stored
	candidate.IP = "127.0.0.1"
	candidate.Address = "https://127.0.0.1:53843"
	candidate.PublicKey = hostSelf.PublicKey
	candidate.Access = "discovered"
	clientServer.ObserveDiscoveredDevice(candidate, "test")
	var moved model.Device
	var err error
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		moved, err = clientStore.Device(hostSelf.ID)
		if err == nil && moved.Address == candidate.Address {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || moved.Address != candidate.Address || moved.Access != "allowed" || moved.PublicKey != hostSelf.PublicKey {
		t.Fatalf("signed endpoint move was not persisted: %#v %v", moved, err)
	}

	rejected := candidate
	rejected.Address = "https://127.0.0.1:53844"
	clientServer.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"deviceId":"` + hostSelf.ID + `","fingerprint":"` + hostSelf.Fingerprint + `","publicKey":"` + hostSelf.PublicKey + `","address":"https://127.0.0.1:53844","nonce":"invalid","signature":"invalid"}`))
	})}}
	if _, err := clientServer.proveDeviceEndpoint(context.Background(), moved, rejected); err == nil {
		t.Fatal("unsigned endpoint proof was accepted")
	}
	afterRejected, err := clientStore.Device(hostSelf.ID)
	if err != nil || afterRejected.Address != candidate.Address {
		t.Fatalf("unsigned endpoint move was accepted: %#v %v", afterRejected, err)
	}
}

func TestPairingReturnsCapabilityAndRotatesPIN(t *testing.T) {
	server, dataStore, self, _ := setupServer(t)
	printer := model.Printer{
		ID: store.StablePrinterID(self.ID, "Canon_G3010"), SystemName: "Canon_G3010",
		DisplayName: "Canon G3010", Status: "ready", Capabilities: []string{"Color", "A4"},
	}
	if err := dataStore.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	clientPublicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	body := pairingRequest{
		PIN: self.PairingPIN,
		Device: model.Device{
			ID: "dev_client", OwnerName: "Client Owner", Hostname: "CLIENT-01", Fingerprint: identity.Fingerprint(clientPublicKey), PublicKey: clientPublicKey,
		},
	}
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:53843/v1/public/pair", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "192.168.1.22:51000"
	recorder := httptest.NewRecorder()
	server.PublicHandler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("pairing failed: %d %s", recorder.Code, recorder.Body.String())
	}
	var response pairingResponse
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if len(response.Printers) != 1 || response.Printers[0].CapabilityToken == "" {
		t.Fatalf("missing printer capability: %#v", response.Printers)
	}
	if response.CatalogToken == "" {
		t.Fatal("pairing response did not include a printer catalog capability")
	}
	if response.ProtocolVersion != buildinfo.ProtocolVersion || response.Build.Version == "" || response.Build.Commit == "" {
		t.Fatalf("pairing response did not include compatible build metadata: %#v", response)
	}
	device, err := dataStore.Device("dev_client")
	if err != nil || device.Access != "allowed" {
		t.Fatalf("requester was not authorized: %#v %v", device, err)
	}
	if server.selfSnapshot().PairingPIN == self.PairingPIN {
		t.Fatal("pairing PIN was not rotated")
	}
}

func TestPublicPairingRateLimitsRepeatedGuesses(t *testing.T) {
	server, _, self, _ := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	invalidPIN := "000000"
	if strings.ReplaceAll(self.PairingPIN, "-", "") == invalidPIN {
		invalidPIN = "111111"
	}
	body := pairingRequest{PIN: invalidPIN, Device: model.Device{ID: "guessing_client", OwnerName: "Client", Hostname: "CLIENT", Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey}}
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 5; attempt++ {
		request := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:53843/v1/public/pair", bytes.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		request.RemoteAddr = "192.168.1.77:51000"
		recorder := httptest.NewRecorder()
		server.PublicHandler().ServeHTTP(recorder, request)
		want := http.StatusForbidden
		if attempt == 5 {
			want = http.StatusTooManyRequests
		}
		if recorder.Code != want {
			t.Fatalf("attempt %d returned %d, want %d: %s", attempt, recorder.Code, want, recorder.Body.String())
		}
		if attempt == 5 && recorder.Header().Get("Retry-After") == "" {
			t.Fatal("rate-limited response omitted Retry-After")
		}
	}
}

func TestLocalJobCreationRejectsFilesOutsideAgentSpool(t *testing.T) {
	server, dataStore, self, _ := setupServer(t)
	printer := model.Printer{ID: "printer_local_job", SystemName: "Canon", DisplayName: "Canon", Status: "ready"}
	if err := dataStore.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "private.pdf")
	if err := os.WriteFile(outside, []byte("private document"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"printerId": printer.ID, "filePath": outside, "copies": 1})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/jobs", bytes.NewReader(payload))
	request.Header.Set("Authorization", "Bearer local-test-token")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("outside file was accepted: %d %s", recorder.Code, recorder.Body.String())
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("rejected outside file was changed: %v", err)
	}
}

func TestPrinterCatalogSyncAddsNewSharesWithoutPairingAgain(t *testing.T) {
	hostServer, hostStore, hostSelf, _ := setupServer(t)
	clientServer, clientStore, clientSelf, clientSystem := setupServer(t)
	first := model.Printer{ID: store.StablePrinterID(hostSelf.ID, "Canon_G2030"), SystemName: "Canon_G2030", DisplayName: "Canon G2030 series", Status: "ready"}
	second := model.Printer{ID: store.StablePrinterID(hostSelf.ID, "Zebra_ZD220"), SystemName: "Zebra_ZD220", DisplayName: "Zebra ZD220 (203 dpi) - ZPL", Status: "ready"}
	if err := hostStore.ReplaceLocalPrinters(hostSelf, []model.Printer{first}); err != nil {
		t.Fatal(err)
	}
	if err := hostStore.SetPrinterShared(first.ID, true); err != nil {
		t.Fatal(err)
	}
	clientOnHost := model.Device{
		ID: clientSelf.ID, OwnerName: clientSelf.OwnerName, Hostname: clientSelf.Hostname,
		Fingerprint: clientSelf.Fingerprint, Status: "online", Access: "discovered", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := hostStore.UpsertDevice(clientOnHost); err != nil {
		t.Fatal(err)
	}
	if err := hostStore.CompleteDevicePairing(clientSelf.ID); err != nil {
		t.Fatal(err)
	}
	legacyGrant, err := hostStore.EnsurePrinterGrant(first.ID, clientSelf.ID)
	if err != nil {
		t.Fatal(err)
	}
	hostOnClient := model.Device{
		ID: hostSelf.ID, OwnerName: hostSelf.OwnerName, Hostname: hostSelf.Hostname,
		IP: "127.0.0.1", Address: "https://host.test", Fingerprint: hostSelf.Fingerprint,
		Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := clientStore.UpsertDevice(hostOnClient); err != nil {
		t.Fatal(err)
	}
	remoteFirst := first
	remoteFirst.Address = hostOnClient.Address
	remoteFirst.IPPURI = "ipp://127.0.0.1:53845/ipp-bridge/" + hostSelf.ID + "/" + first.ID
	remoteFirst.RemoteToken = legacyGrant
	if err := clientStore.UpsertRemotePrinters(hostOnClient, []model.Printer{remoteFirst}); err != nil {
		t.Fatal(err)
	}
	clientServer.remote = &http.Client{Transport: handlerTransport{handler: hostServer.PublicHandler()}}

	if err := hostStore.ReplaceLocalPrinters(hostSelf, []model.Printer{first, second}); err != nil {
		t.Fatal(err)
	}
	if err := hostStore.SetPrinterShared(second.ID, true); err != nil {
		t.Fatal(err)
	}
	changed, bootstrapped, err := clientServer.syncRemoteCatalog(context.Background(), hostOnClient, legacyGrant)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || !bootstrapped {
		t.Fatalf("legacy relationship was not upgraded: changed=%t bootstrapped=%t", changed, bootstrapped)
	}
	storedHost, err := clientStore.Device(hostSelf.ID)
	if err != nil || storedHost.CatalogToken == "" {
		t.Fatalf("catalog capability was not persisted: %#v %v", storedHost, err)
	}
	state, err := clientStore.State(clientSelf)
	if err != nil {
		t.Fatal(err)
	}
	remoteIDs := map[string]bool{}
	for _, printer := range state.Printers {
		if printer.Source == "remote" {
			remoteIDs[printer.ID] = true
		}
	}
	if !remoteIDs[first.ID] || !remoteIDs[second.ID] || len(remoteIDs) != 2 {
		t.Fatalf("newly shared printer did not sync: %#v", state.Printers)
	}
	if err := clientStore.SetPrinterSystemName(second.ID, "RelayPrint_Zebra_123456"); err != nil {
		t.Fatal(err)
	}
	previousSecond, err := clientStore.Printer(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	storedHost.Address = "https://host-new.test"
	storedHost.IP = "192.168.1.55"
	if err := clientStore.UpsertDevice(storedHost); err != nil {
		t.Fatal(err)
	}
	changed, bootstrapped, err = clientServer.syncRemoteCatalog(context.Background(), storedHost, storedHost.CatalogToken)
	if err != nil || !changed || bootstrapped {
		t.Fatalf("host endpoint reconciliation failed: changed=%t bootstrapped=%t err=%v", changed, bootstrapped, err)
	}
	if clientSystem.reconfiguredName != "" || previousSecond.IPPURI != "ipp://127.0.0.1:53845/ipp-bridge/"+hostSelf.ID+"/"+second.ID {
		t.Fatalf("host address change should not rewrite the stable loopback queue: %#v previous=%#v", clientSystem, previousSecond)
	}

	if err := hostStore.SetPrinterShared(first.ID, false); err != nil {
		t.Fatal(err)
	}
	storedHost, err = clientStore.Device(hostSelf.ID)
	if err != nil {
		t.Fatal(err)
	}
	changed, bootstrapped, err = clientServer.syncRemoteCatalog(context.Background(), storedHost, storedHost.CatalogToken)
	if err != nil || !changed || bootstrapped {
		t.Fatalf("unshared printer reconciliation failed: changed=%t bootstrapped=%t err=%v", changed, bootstrapped, err)
	}
	if _, err := clientStore.Printer(first.ID); err == nil {
		t.Fatal("unshared and uninstalled remote printer remained visible")
	}
	if _, err := clientStore.Printer(second.ID); err != nil {
		t.Fatalf("still-shared printer disappeared: %v", err)
	}
}

func TestPrinterCatalogAuthorizationFailureRequiresReconnection(t *testing.T) {
	server, dataStore, _, _ := setupServer(t)
	device := model.Device{
		ID: "forgotten_host", OwnerName: "Forgotten Host", Hostname: "HOST-OLD",
		Address: "https://host.test", Fingerprint: "fingerprint", PublicKey: "public-key",
		CatalogToken: "catalog-token", Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	server.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})}}
	_, _, err := server.syncRemoteCatalog(context.Background(), device, device.CatalogToken)
	var reconnect *catalog.ReconnectRequiredError
	if !errors.As(err, &reconnect) {
		t.Fatalf("authorization failure did not require reconnection: %v", err)
	}
	stored, storedErr := dataStore.Device(device.ID)
	if storedErr != nil || stored.Status != "reconnect_required" {
		t.Fatalf("device was not marked for reconnection: %#v %v", stored, storedErr)
	}
}

func TestBlockingDeviceCancelsInFlightCatalogRefresh(t *testing.T) {
	server, dataStore, _, _ := setupServer(t)
	device := model.Device{
		ID: "catalog_blocked_during_refresh", OwnerName: "Remote Host", Hostname: "REMOTE-HOST",
		Address: "https://192.168.1.30:53843", Fingerprint: "fingerprint",
		CatalogToken: "catalog-token", Status: "online", Access: "allowed",
		LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	server.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		started <- struct{}{}
		<-request.Context().Done()
		cancelled <- struct{}{}
		w.WriteHeader(http.StatusRequestTimeout)
	})}}
	state, err := dataStore.State(server.selfSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	server.catalog.Schedule(state)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("catalog refresh did not start")
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/devices/"+device.ID+"/access", strings.NewReader(`{"access":"blocked"}`))
	request.Header.Set("Authorization", "Bearer local-test-token")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("block request failed: %d %s", recorder.Code, recorder.Body.String())
	}
	select {
	case <-cancelled:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("blocking the device did not cancel its in-flight catalog refresh")
	}
	stored, err := dataStore.Device(device.ID)
	if err != nil || stored.Access != "blocked" {
		t.Fatalf("device was not left blocked: %#v %v", stored, err)
	}
}

func TestRemotePrinterInstallAndRemoveUsesNativeQueue(t *testing.T) {
	server, dataStore, self, system := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	device := model.Device{
		ID: "dev_host", OwnerName: "Remote Owner", Hostname: "REMOTE-01", IP: "192.168.1.30",
		Address: "https://192.168.1.30:53843", Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey, Status: "online", Access: "allowed",
	}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: "remote_printer", DisplayName: "Remote Canon", HostDeviceID: device.ID, Status: "ready",
		Address: device.Address, IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/dev_host/remote_printer", RemoteToken: "capability-token", Capabilities: []string{"A4"},
	}
	if err := dataStore.UpsertRemotePrinters(device, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	allowRemotePrinterPreflight(t, server)
	request := httptest.NewRequest(http.MethodPost, "/v1/printers/remote_printer/install", nil)
	request.Header.Set("Authorization", "Bearer local-test-token")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("install failed: %d %s", recorder.Code, recorder.Body.String())
	}
	if system.installedURI != printer.IPPURI {
		t.Fatalf("unexpected native calls: %#v", system)
	}
	state, err := dataStore.State(self)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, current := range state.Printers {
		if current.ID == printer.ID {
			found = current.SystemName == "RelayPrint_Remote_123456"
		}
	}
	if !found {
		t.Fatalf("remote printer was not persisted as installed: %#v", state.Printers)
	}

	removeRequest := httptest.NewRequest(http.MethodPost, "/v1/printers/remote_printer/remove", nil)
	removeRequest.Header.Set("Authorization", "Bearer local-test-token")
	removeRecorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(removeRecorder, removeRequest)
	if removeRecorder.Code != http.StatusOK || system.removedName != "RelayPrint_Remote_123456" {
		t.Fatalf("remove failed: %d %s system=%#v", removeRecorder.Code, removeRecorder.Body.String(), system)
	}
}

func TestRemotePrinterInstallReturnsActionablePlatformError(t *testing.T) {
	server, dataStore, _, system := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	device := model.Device{
		ID: "dev_install_host", OwnerName: "Remote Owner", Hostname: "REMOTE-02", IP: "192.168.1.31",
		Address: "https://192.168.1.31:53843", Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey, Status: "online", Access: "allowed",
	}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: "remote_install_failure", DisplayName: "Remote Zebra", HostDeviceID: device.ID, Status: "ready",
		Address: device.Address, IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/dev_install_host/remote_install_failure", RemoteToken: "capability-token",
	}
	if err := dataStore.UpsertRemotePrinters(device, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	allowRemotePrinterPreflight(t, server)
	system.installErr = platform.NewInstallError("spooler_unavailable", "Spooler Stopped")
	request := httptest.NewRequest(http.MethodPost, "/v1/printers/remote_install_failure/install", nil)
	request.Header.Set("Authorization", "Bearer local-test-token")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadGateway || !strings.Contains(recorder.Body.String(), `"code":"spooler_unavailable"`) || strings.Contains(recorder.Body.String(), "Spooler Stopped") {
		t.Fatalf("install error was not stable and sanitized: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestRemotePrinterInstallRequiresReachableHostBeforeCreatingQueue(t *testing.T) {
	server, dataStore, _, system := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	device := model.Device{
		ID: "dev_offline_host", OwnerName: "Remote Owner", Hostname: "REMOTE-03", IP: "192.168.1.32",
		Address: "https://192.168.1.32:53843", Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey, Status: "offline", Access: "allowed",
	}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: "remote_offline_printer", DisplayName: "Remote Canon", HostDeviceID: device.ID, Status: "offline",
		Address: device.Address, IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/dev_offline_host/remote_offline_printer", RemoteToken: "capability-token",
	}
	if err := dataStore.UpsertRemotePrinters(device, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	server.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})}}

	request := httptest.NewRequest(http.MethodPost, "/v1/printers/remote_offline_printer/install", nil)
	request.Header.Set("Authorization", "Bearer local-test-token")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), `"code":"printer_connection_unavailable"`) {
		t.Fatalf("unreachable host returned %d: %s", recorder.Code, recorder.Body.String())
	}
	if system.installedName != "" {
		t.Fatalf("native queue was created before the host preflight succeeded: %#v", system)
	}
}

func TestRemotePrinterInstallRollsBackUnverifiedQueue(t *testing.T) {
	server, dataStore, _, system := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	device := model.Device{
		ID: "dev_verify_host", OwnerName: "Remote Owner", Hostname: "REMOTE-04", IP: "192.168.1.33",
		Address: "https://192.168.1.33:53843", Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey, Status: "online", Access: "allowed",
	}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: "remote_verify_printer", DisplayName: "Remote Canon", HostDeviceID: device.ID, Status: "ready",
		Address: device.Address, IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/dev_verify_host/remote_verify_printer", RemoteToken: "capability-token",
	}
	if err := dataStore.UpsertRemotePrinters(device, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	allowRemotePrinterPreflight(t, server)
	system.installed = false

	request := httptest.NewRequest(http.MethodPost, "/v1/printers/remote_verify_printer/install", nil)
	request.Header.Set("Authorization", "Bearer local-test-token")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadGateway || !strings.Contains(recorder.Body.String(), `"code":"queue_verification_failed"`) {
		t.Fatalf("unverified queue returned %d: %s", recorder.Code, recorder.Body.String())
	}
	if system.removedName != "RelayPrint_Remote_123456" {
		t.Fatalf("unverified native queue was not rolled back: %#v", system)
	}
}

func TestLocalIPPProxyKeepsCapabilityOutOfQueueURL(t *testing.T) {
	server, dataStore, _, _ := setupServer(t)
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	device := model.Device{
		ID: "host_proxy", OwnerName: "Host", Hostname: "HOST", IP: "192.168.1.30", Address: "https://192.168.1.30:53843",
		Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey, Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: "printer_proxy", DisplayName: "Proxy Printer", Address: device.Address,
		IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/host_proxy/printer_proxy", RemoteToken: "sensitive-capability", Status: "ready",
	}
	if err := dataStore.UpsertRemotePrinters(device, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	server.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/ipp/printer_proxy/sensitive-capability" {
			t.Fatalf("proxy used unexpected host path: %s", request.URL.Path)
		}
		upstreamTransportURI := "https://192.168.1.30:53843/ipp/printer_proxy/sensitive-capability"
		upstreamPrinterURI := "ipps://192.168.1.30:53843/ipp/printer_proxy/sensitive-capability"
		response := goipp.NewResponse(goipp.DefaultVersion, goipp.StatusOk, 7)
		response.Operation = goipp.Attributes{
			goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")),
			goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")),
		}
		response.Printer = goipp.Attributes{
			goipp.MakeAttr("printer-uri-supported", goipp.TagURI, goipp.String(upstreamPrinterURI)),
			goipp.MakeAttr("printer-icons", goipp.TagURI, goipp.String(upstreamTransportURI+"/icon.png")),
		}
		response.Job = goipp.Attributes{
			goipp.MakeAttr("job-uri", goipp.TagURI, goipp.String(upstreamPrinterURI+"/jobs/19")),
		}
		w.Header().Set("Content-Type", "application/ipp")
		if err := response.Encode(w); err != nil {
			t.Fatal(err)
		}
	})}}
	request := httptest.NewRequest(http.MethodPost, "/ipp-bridge/host_proxy/printer_proxy", strings.NewReader("ipp-request"))
	request.Header.Set("Content-Type", "application/ipp")
	recorder := httptest.NewRecorder()
	server.LocalIPPHandler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("local IPP proxy failed: %d %s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(printer.IPPURI, printer.RemoteToken) {
		t.Fatal("operating-system queue URL contains the remote capability")
	}
	if strings.Contains(recorder.Body.String(), printer.RemoteToken) {
		t.Fatal("proxied IPP response contains the remote capability")
	}
	proxied := &goipp.Message{}
	if err := proxied.Decode(strings.NewReader(recorder.Body.String())); err != nil {
		t.Fatalf("proxied IPP response is invalid: %v", err)
	}
	for _, attributes := range []goipp.Attributes{proxied.Printer, proxied.Job} {
		for _, attribute := range attributes {
			for _, value := range attribute.Values {
				if value.T == goipp.TagURI && !strings.HasPrefix(value.V.String(), printer.IPPURI) {
					t.Fatalf("IPP URI was not translated to the loopback queue: %s=%s", attribute.Name, value.V.String())
				}
			}
		}
	}
}

func TestSanitizeIPPProxyResponseRewritesSecurePrinterScheme(t *testing.T) {
	upstreamTransportURI := "https://192.168.1.30:53843/ipp/printer_proxy/sensitive-capability"
	upstreamPrinterURI := "ipps://192.168.1.30:53843/ipp/printer_proxy/sensitive-capability"
	localURI := "ipp://127.0.0.1:53845/ipp-bridge/host_proxy/printer_proxy"
	response := goipp.NewResponse(goipp.DefaultVersion, goipp.StatusOk, 19)
	response.Operation = goipp.Attributes{
		goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")),
		goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")),
	}
	response.Printer = goipp.Attributes{
		goipp.MakeAttr("printer-uri-supported", goipp.TagURI, goipp.String(upstreamPrinterURI)),
	}
	encoded, err := response.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}

	sanitized, err := sanitizeIPPProxyResponse(encoded, upstreamTransportURI, localURI, "sensitive-capability")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sanitized, []byte("sensitive-capability")) {
		t.Fatal("secure IPP URI retained the remote capability")
	}
	decoded := &goipp.Message{}
	if err := decoded.DecodeBytes(sanitized); err != nil {
		t.Fatal(err)
	}
	if got := decoded.Printer[0].Values[0].V.String(); got != localURI {
		t.Fatalf("secure IPP URI was not rewritten: %q", got)
	}
}

func TestLocalIPPProxyRejectsUntranslatedCapability(t *testing.T) {
	response := goipp.NewResponse(goipp.DefaultVersion, goipp.StatusOk, 11)
	response.Operation = goipp.Attributes{
		goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")),
		goipp.MakeAttr("status-message", goipp.TagText, goipp.String("leaked-sensitive-capability")),
	}
	encoded, err := response.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	_, err = sanitizeIPPProxyResponse(
		encoded,
		"https://192.168.1.30:53843/ipp/printer_proxy/sensitive-capability",
		"ipp://127.0.0.1:53845/ipp-bridge/host_proxy/printer_proxy",
		"sensitive-capability",
	)
	if err == nil {
		t.Fatal("IPP response with an untranslated capability was accepted")
	}
	if !errors.Is(err, errIPPProxyCapability) || ippProxyFailureStage(err) != "capability" {
		t.Fatalf("capability failure was not classified safely: %v", err)
	}
}

func TestRemoteQueueUsesConfiguredLocalIPPProxyPort(t *testing.T) {
	server, _, _, _ := setupServer(t)
	server.ippProxyPort = 54991
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	device := model.Device{
		ID: "host_dynamic_proxy", Address: "https://192.168.1.31:53843",
		Fingerprint: identity.Fingerprint(publicKey), PublicKey: publicKey,
	}
	printers, err := server.validateRemotePrinterCatalog(device, []pairingPrinter{{
		Printer:         model.Printer{ID: "printer_dynamic", DisplayName: "Dynamic Proxy Printer"},
		CapabilityToken: "capability-token",
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := "ipp://127.0.0.1:54991/ipp-bridge/host_dynamic_proxy/printer_dynamic"
	if len(printers) != 1 || printers[0].IPPURI != want {
		t.Fatalf("queue URI did not use configured proxy port: %#v", printers)
	}
}

func TestForgetDeviceRemovesQueuesAndRevokesLocalAccess(t *testing.T) {
	server, dataStore, self, system := setupServer(t)
	localPrinter := model.Printer{ID: "local_printer", SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready"}
	if err := dataStore.ReplaceLocalPrinters(self, []model.Printer{localPrinter}); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetPrinterShared(localPrinter.ID, true); err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "dev_host", OwnerName: "Remote Owner", Hostname: "REMOTE-01", IP: "192.168.1.30", Address: "https://192.168.1.30:53843", Fingerprint: "11:22:33", Status: "online", Access: "allowed", LastSeen: "2026-07-14T00:00:00Z"}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	grant, err := dataStore.EnsurePrinterGrant(localPrinter.ID, device.ID)
	if err != nil {
		t.Fatal(err)
	}
	remotePrinter := model.Printer{ID: "remote_printer", DisplayName: "Remote Canon", HostDeviceID: device.ID, Status: "ready", Address: device.Address, IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/dev_host/remote_printer", RemoteToken: "capability-token"}
	if err := dataStore.UpsertRemotePrinters(device, []model.Printer{remotePrinter}); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetPrinterSystemName(remotePrinter.ID, "RelayPrint_Remote_123456"); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/devices/dev_host/forget", nil)
	request.Header.Set("Authorization", "Bearer local-test-token")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("forget device failed: %d %s", recorder.Code, recorder.Body.String())
	}
	if system.removedName != "RelayPrint_Remote_123456" {
		t.Fatalf("installed queue was not removed: %#v", system)
	}
	if _, err := dataStore.Device(device.ID); err == nil {
		t.Fatal("forgotten device remained in the store")
	}
	if _, err := dataStore.Printer(remotePrinter.ID); err == nil {
		t.Fatal("forgotten device remote printer remained in the store")
	}
	if _, err := dataStore.ValidatePrinterGrant(localPrinter.ID, grant); err == nil {
		t.Fatal("forgotten device retained a local printer grant")
	}
}

func TestManualProbeAddsDiscoveredDeviceWithoutTrustingPrinters(t *testing.T) {
	hostServer, _, hostSelf, _ := setupServer(t)
	clientServer, clientStore, _, _ := setupServer(t)
	clientServer.remote = &http.Client{
		Transport:     handlerTransport{handler: hostServer.PublicHandler()},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	body := strings.NewReader(`{"address":"192.168.1.30:53843"}`)
	request := httptest.NewRequest(http.MethodPost, "/v1/devices/probe", body)
	request.Header.Set("Authorization", "Bearer local-test-token")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	clientServer.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("manual probe failed: %d %s", recorder.Code, recorder.Body.String())
	}
	device, err := clientStore.Device(hostSelf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if device.Access != "discovered" || device.IP != "192.168.1.30" || device.Address != "https://192.168.1.30:53843" || len(device.PrinterIDs) != 0 {
		t.Fatalf("manual probe stored unexpected trust: %#v", device)
	}
}

func TestDiscoveredDeviceCannotBeApprovedWithoutPairing(t *testing.T) {
	server, dataStore, _, _ := setupServer(t)
	device := model.Device{ID: "dev_discovered", OwnerName: "Peer", Hostname: "PEER-01", Status: "online", Access: "discovered", LastSeen: "2026-07-14T00:00:00Z"}
	if err := dataStore.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/devices/dev_discovered/access", strings.NewReader(`{"access":"allowed"}`))
	request.Header.Set("Authorization", "Bearer local-test-token")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("discovered device approval was not rejected: %d %s", recorder.Code, recorder.Body.String())
	}
	stored, err := dataStore.Device(device.ID)
	if err != nil || stored.Access != "discovered" {
		t.Fatalf("discovered device trust changed without pairing: %#v %v", stored, err)
	}
}

func TestPublicQueueIsPrivateToPrinterGrantOwner(t *testing.T) {
	server, dataStore, self, _ := setupServer(t)
	printer := model.Printer{ID: "printer_1", SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready"}
	if err := dataStore.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, deviceID := range []string{"device_a", "device_b"} {
		device := model.Device{ID: deviceID, OwnerName: deviceID, Hostname: deviceID, Status: "online", Access: "discovered", LastSeen: "2026-07-14T00:00:00Z"}
		if err := dataStore.UpsertDevice(device); err != nil {
			t.Fatal(err)
		}
		if err := dataStore.CompleteDevicePairing(deviceID); err != nil {
			t.Fatal(err)
		}
	}
	tokenA, err := dataStore.EnsurePrinterGrant(printer.ID, "device_a")
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []model.Job{
		{ID: "job_a", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "a.pdf", Status: "queued"},
		{ID: "job_b", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: "device_b", OwnerName: "B", DocumentName: "b.pdf", Status: "queued"},
	} {
		if err := dataStore.CreateJob(job); err != nil {
			t.Fatal(err)
		}
	}

	queueRequest := httptest.NewRequest(http.MethodGet, "/v1/public/printers/"+printer.ID+"/queue", nil)
	queueRequest.Header.Set("Authorization", "Bearer "+tokenA)
	queueRecorder := httptest.NewRecorder()
	server.PublicHandler().ServeHTTP(queueRecorder, queueRequest)
	var queuePayload struct {
		Jobs []model.Job `json:"jobs"`
	}
	if queueRecorder.Code != http.StatusOK || json.NewDecoder(queueRecorder.Body).Decode(&queuePayload) != nil {
		t.Fatalf("private queue request failed: %d %s", queueRecorder.Code, queueRecorder.Body.String())
	}
	if len(queuePayload.Jobs) != 1 || queuePayload.Jobs[0].ID != "job_a" {
		t.Fatalf("queue leaked another device's job: %#v", queuePayload.Jobs)
	}

	cancelRequest := httptest.NewRequest(http.MethodPost, "/v1/public/printers/"+printer.ID+"/jobs/job_b/cancel", nil)
	cancelRequest.Header.Set("Authorization", "Bearer "+tokenA)
	cancelRecorder := httptest.NewRecorder()
	server.PublicHandler().ServeHTTP(cancelRecorder, cancelRequest)
	if cancelRecorder.Code != http.StatusNotFound {
		t.Fatalf("cross-device JSON cancellation was not rejected: %d %s", cancelRecorder.Code, cancelRecorder.Body.String())
	}
}

func TestClientStateMergesOnlyItsRemoteHostJobs(t *testing.T) {
	hostServer, hostStore, hostSelf, _ := setupServer(t)
	clientServer, clientStore, clientSelf, _ := setupServer(t)
	printer := model.Printer{ID: "printer_host", SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready"}
	if err := hostStore.ReplaceLocalPrinters(hostSelf, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := hostStore.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	clientDevice := model.Device{ID: clientSelf.ID, OwnerName: clientSelf.OwnerName, Hostname: clientSelf.Hostname, Status: "online", Access: "discovered", LastSeen: "2026-07-14T00:00:00Z"}
	if err := hostStore.UpsertDevice(clientDevice); err != nil {
		t.Fatal(err)
	}
	if err := hostStore.CompleteDevicePairing(clientSelf.ID); err != nil {
		t.Fatal(err)
	}
	token, err := hostStore.EnsurePrinterGrant(printer.ID, clientSelf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := hostStore.CreateJob(model.Job{ID: "remote_job", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: clientSelf.ID, OwnerName: clientSelf.OwnerName, DocumentName: "client.pdf", Status: "queued"}); err != nil {
		t.Fatal(err)
	}

	clientServer.remote = &http.Client{Transport: handlerTransport{handler: hostServer.PublicHandler()}}
	hostDevice := model.Device{ID: hostSelf.ID, OwnerName: hostSelf.OwnerName, Hostname: hostSelf.Hostname, IP: "127.0.0.1", Address: "https://host.test", Fingerprint: hostSelf.Fingerprint, Status: "online", Access: "allowed", LastSeen: "2026-07-14T00:00:00Z"}
	if err := clientStore.UpsertDevice(hostDevice); err != nil {
		t.Fatal(err)
	}
	remotePrinter := printer
	remotePrinter.Address = hostDevice.Address
	remotePrinter.IPPURI = "ipp://127.0.0.1:53845/ipp-bridge/" + hostSelf.ID + "/" + printer.ID
	remotePrinter.RemoteToken = token
	if err := clientStore.UpsertRemotePrinters(hostDevice, []model.Printer{remotePrinter}); err != nil {
		t.Fatal(err)
	}

	stateRequest := httptest.NewRequest(http.MethodGet, "/v1/state", nil)
	stateRequest.Header.Set("Authorization", "Bearer local-test-token")
	stateRecorder := httptest.NewRecorder()
	clientServer.LocalHandler("local-test-token").ServeHTTP(stateRecorder, stateRequest)
	var state model.State
	if stateRecorder.Code != http.StatusOK || json.NewDecoder(stateRecorder.Body).Decode(&state) != nil {
		t.Fatalf("client state failed: %d %s", stateRecorder.Code, stateRecorder.Body.String())
	}
	found := false
	for _, job := range state.Jobs {
		found = found || job.ID == "remote_job"
	}
	if !found {
		t.Fatalf("remote host queue was not merged: %#v", state.Jobs)
	}

	cancelRequest := httptest.NewRequest(http.MethodPost, "/v1/printers/"+printer.ID+"/jobs/remote_job/cancel", nil)
	cancelRequest.Header.Set("Authorization", "Bearer local-test-token")
	cancelRecorder := httptest.NewRecorder()
	clientServer.LocalHandler("local-test-token").ServeHTTP(cancelRecorder, cancelRequest)
	if cancelRecorder.Code != http.StatusOK {
		t.Fatalf("remote cancellation failed: %d %s", cancelRecorder.Code, cancelRecorder.Body.String())
	}
	stored, err := hostStore.Job("remote_job")
	if err != nil || stored.Status != "cancelled" {
		t.Fatalf("host job was not cancelled: %#v %v", stored, err)
	}
}

func TestRemoteCancelPreservesHostError(t *testing.T) {
	clientServer, clientStore, clientSelf, _ := setupServer(t)
	hostDevice := model.Device{ID: "host_device", OwnerName: "Host", Hostname: "HOST-01", IP: "127.0.0.1", Address: "https://host.test", Status: "online", Access: "allowed", LastSeen: "2026-07-14T00:00:00Z"}
	if err := clientStore.UpsertDevice(hostDevice); err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{ID: "printer_host", DisplayName: "Canon G3010", Address: hostDevice.Address, IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/host_device/printer_host", RemoteToken: "grant-token", Status: "ready"}
	if err := clientStore.UpsertRemotePrinters(hostDevice, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	clientServer.remote = &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/public/printers/printer_host/jobs/remote_job/cancel" {
			t.Fatalf("unexpected remote cancel path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"code":"native_cancel_failed","message":"Windows could not confirm cancellation"}`))
	})}}

	request := httptest.NewRequest(http.MethodPost, "/v1/printers/printer_host/jobs/remote_job/cancel", nil)
	request.Header.Set("Authorization", "Bearer local-test-token")
	recorder := httptest.NewRecorder()
	clientServer.LocalHandler("local-test-token").ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("host status was not preserved: %d %s", recorder.Code, recorder.Body.String())
	}
	var payload map[string]string
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload["code"] != "native_cancel_failed" || payload["message"] != "Windows could not confirm cancellation" {
		t.Fatalf("host error was not preserved: %#v", payload)
	}
	_ = clientSelf
}
