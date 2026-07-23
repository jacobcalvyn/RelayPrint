package integration_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"relayprint/services/agent/internal/api"
	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/platform"
	"relayprint/services/agent/internal/store"
)

type qualificationSystem struct {
	mu       sync.Mutex
	printers []model.Printer
}

type handlerTransport struct {
	handler http.Handler
}

func (transport handlerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	transport.handler.ServeHTTP(recorder, request)
	return recorder.Result(), nil
}

func (s *qualificationSystem) ListPrinters(string) ([]model.Printer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.Printer(nil), s.printers...), nil
}

func (s *qualificationSystem) setPrinters(printers ...model.Printer) {
	s.mu.Lock()
	s.printers = append([]model.Printer(nil), printers...)
	s.mu.Unlock()
}

func (*qualificationSystem) InstallRemote(displayName, _ string) (string, error) {
	return "RelayPrint - " + displayName, nil
}
func (*qualificationSystem) ReconfigureRemote(string, string, string, string) error { return nil }
func (*qualificationSystem) RemoveRemote(string) error                              { return nil }
func (*qualificationSystem) IsInstalled(string) (bool, error)                       { return true, nil }
func (*qualificationSystem) OpenPrinterSettings() error                             { return nil }
func (*qualificationSystem) Print(string, string, int, model.PrintTicket) (string, error) {
	return "native-1", nil
}
func (*qualificationSystem) JobStatus(string, string) (platform.JobState, error) {
	return platform.JobState{Status: "completed"}, nil
}
func (*qualificationSystem) Cancel(string, string) error { return nil }

func TestPairedClientRefreshesNewSharedPrinterWithoutPairingAgain(t *testing.T) {
	t.Setenv("RELAYPRINT_SECRET_BACKEND", "file")
	hostStore, hostSelf := openQualificationStore(t, "host", "HOST")
	clientStore, clientSelf := openQualificationStore(t, "client", "CLIENT")

	hostSystem := &qualificationSystem{}
	first := model.Printer{
		ID: "printer_one", SystemName: "Printer One", DisplayName: "Printer One", Status: "ready", Capabilities: []string{"application/pdf"},
		PrintProfile: model.PrinterPrintProfile{
			Media: []model.MediaSize{{Name: "om_100x150mm_100x150mm", WidthMicrons: 100000, HeightMicrons: 150000}}, DefaultMedia: "om_100x150mm_100x150mm",
			ColorModes: []string{"monochrome"}, DefaultColorMode: "monochrome", Sides: []string{"one-sided"}, DefaultSides: "one-sided", ResolutionsDPI: []int{203}, DefaultResolutionDPI: 203,
		},
	}
	second := model.Printer{ID: "printer_two", SystemName: "Printer Two", DisplayName: "Printer Two", Status: "ready", Capabilities: []string{"application/pdf"}}
	hostSystem.setPrinters(first)
	refreshHost := refreshQualificationPrinters(hostStore, hostSystem, hostSelf)
	if err := refreshHost(); err != nil {
		t.Fatal(err)
	}
	if err := hostStore.SetPrinterShared(first.ID, true); err != nil {
		t.Fatal(err)
	}

	hostAPI, err := api.New(hostStore, hostSystem, hostSelf, refreshHost, filepath.Join(t.TempDir(), "host-spool"), false, nil, 55001)
	if err != nil {
		t.Fatal(err)
	}
	hostDevice := model.Device{
		ID: hostSelf.ID, OwnerName: hostSelf.OwnerName, Hostname: hostSelf.Hostname,
		IP: "127.0.0.1", Address: "https://127.0.0.1:53843", Fingerprint: hostSelf.Fingerprint, PublicKey: hostSelf.PublicKey,
		Status: "online", Access: "discovered", PrinterIDs: []string{}, LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := clientStore.UpsertDevice(hostDevice); err != nil {
		t.Fatal(err)
	}
	clientSystem := &qualificationSystem{}
	clientAPI, err := api.NewWithOptions(clientStore, clientSystem, clientSelf, func() error { return nil }, filepath.Join(t.TempDir(), "client-spool"), false, nil, 55002, api.Options{
		RemoteClient: &http.Client{Transport: handlerTransport{handler: hostAPI.PublicHandler()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	local := clientAPI.LocalHandler("qualification-token")
	pair := httptest.NewRequest(http.MethodPost, "/v1/devices/"+hostSelf.ID+"/pair", strings.NewReader(`{"pin":"`+hostSelf.PairingPIN+`"}`))
	pair.Header.Set("Authorization", "Bearer qualification-token")
	pair.Header.Set("Content-Type", "application/json")
	pairResult := httptest.NewRecorder()
	local.ServeHTTP(pairResult, pair)
	if pairResult.Code != http.StatusOK {
		t.Fatalf("pairing failed: %d %s", pairResult.Code, pairResult.Body.String())
	}
	assertRemotePrinterCount(t, clientStore, clientSelf, 1)
	remoteFirst, err := clientStore.Printer(first.ID)
	if err != nil || remoteFirst.PrintProfile.DefaultMedia != first.PrintProfile.DefaultMedia || remoteFirst.PrintProfile.DefaultResolutionDPI != 203 {
		t.Fatalf("printer profile did not cross the paired catalog: got=%#v err=%v", remoteFirst.PrintProfile, err)
	}

	hostSystem.setPrinters(first, second)
	if err := refreshHost(); err != nil {
		t.Fatal(err)
	}
	if err := hostStore.SetPrinterShared(second.ID, true); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		request := httptest.NewRequest(http.MethodGet, "/v1/state", nil)
		request.Header.Set("Authorization", "Bearer qualification-token")
		result := httptest.NewRecorder()
		local.ServeHTTP(result, request)
		if result.Code != http.StatusOK {
			t.Fatalf("state refresh failed: %d %s", result.Code, result.Body.String())
		}
		var state model.State
		if err := json.Unmarshal(result.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		remoteCount := 0
		for _, printer := range state.Printers {
			if printer.Source == "remote" {
				remoteCount++
			}
		}
		if remoteCount == 2 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	assertRemotePrinterCount(t, clientStore, clientSelf, 2)
}

func openQualificationStore(t *testing.T, owner, hostname string) (*store.Store, model.SelfDevice) {
	t.Helper()
	dataStore, err := store.Open(filepath.Join(t.TempDir(), "relayprint.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataStore.Close() })
	self, err := dataStore.EnsureSelf(owner, hostname)
	if err != nil {
		t.Fatal(err)
	}
	return dataStore, self
}

func refreshQualificationPrinters(dataStore *store.Store, system *qualificationSystem, self model.SelfDevice) func() error {
	return func() error {
		printers, err := system.ListPrinters(self.ID)
		if err != nil {
			return err
		}
		return dataStore.ReplaceLocalPrinters(self, printers)
	}
}

func assertRemotePrinterCount(t *testing.T, dataStore *store.Store, self model.SelfDevice, want int) {
	t.Helper()
	state, err := dataStore.State(self)
	if err != nil {
		t.Fatal(err)
	}
	got := 0
	for _, printer := range state.Printers {
		if printer.Source == "remote" {
			got++
		}
	}
	if got != want {
		t.Fatalf("unexpected remote printer count: got %d want %d", got, want)
	}
}
