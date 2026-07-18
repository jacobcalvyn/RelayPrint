package pairing

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
)

type fakeStore struct {
	devices      map[string]model.Device
	printers     []model.Printer
	consumedPIN  string
	consumedFrom string
}

func (f *fakeStore) Device(id string) (model.Device, error) {
	device, ok := f.devices[id]
	if !ok {
		return model.Device{}, sql.ErrNoRows
	}
	return device, nil
}

func (f *fakeStore) ConsumePairingPIN(source, provided string, _ time.Time) (string, error) {
	f.consumedFrom = source
	f.consumedPIN = provided
	return "654321", nil
}

func (f *fakeStore) UpsertDevice(device model.Device) error {
	f.devices[device.ID] = device
	return nil
}

func (f *fakeStore) CompleteDevicePairing(id string) error {
	device := f.devices[id]
	device.Access = "allowed"
	f.devices[id] = device
	return nil
}

func (f *fakeStore) State(self model.SelfDevice) (model.State, error) {
	return model.State{Self: self, Printers: f.printers}, nil
}

func (f *fakeStore) EnsurePrinterGrant(printerID, deviceID string) (string, error) {
	return "grant:" + printerID + ":" + deviceID, nil
}

func (f *fakeStore) EnsureDeviceCatalogToken(deviceID string) (string, error) {
	return "catalog:" + deviceID, nil
}

func (f *fakeStore) AuthorizeDeviceCatalog(deviceID, token string) (string, bool, error) {
	if token != "catalog:"+deviceID {
		return "", false, errors.New("invalid token")
	}
	return token, false, nil
}

func TestAcceptPairsRequesterAndBuildsSharedCatalog(t *testing.T) {
	publicKey, _, err := identity.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	self := model.SelfDevice{ID: "host", OwnerName: "Host Owner", Hostname: "HOST", Fingerprint: "host-fingerprint", PublicKey: "host-key"}
	dataStore := &fakeStore{
		devices: map[string]model.Device{},
		printers: []model.Printer{
			{ID: "shared", SystemName: "secret-queue", Source: "local", Shared: true},
			{ID: "private", SystemName: "private-queue", Source: "local", Shared: false},
		},
	}
	service := New(dataStore, func() model.SelfDevice { return self })
	now := time.Date(2026, 7, 18, 10, 0, 0, 0, time.UTC)
	requester := model.Device{ID: "client", OwnerName: "Client", Hostname: "CLIENT", PublicKey: publicKey, Fingerprint: identity.Fingerprint(publicKey)}

	result, err := service.Accept(requester, "123456", "192.168.1.20", "192.168.1.20", now)
	if err != nil {
		t.Fatal(err)
	}
	if result.NewPIN != "654321" || result.CatalogToken != "catalog:client" || result.Host.ID != self.ID {
		t.Fatalf("unexpected pairing result: %+v", result)
	}
	if dataStore.consumedPIN != "123456" || dataStore.consumedFrom != "192.168.1.20" {
		t.Fatalf("pairing code was not consumed for the requester: %+v", dataStore)
	}
	paired := dataStore.devices[requester.ID]
	if paired.Access != "allowed" || paired.IP != "192.168.1.20" || paired.LastSeen != now.Format(time.RFC3339) {
		t.Fatalf("requester was not paired correctly: %+v", paired)
	}
	if len(result.Printers) != 1 || result.Printers[0].ID != "shared" || result.Printers[0].SystemName != "" || result.Printers[0].CapabilityToken == "" {
		t.Fatalf("unexpected shared catalog: %+v", result.Printers)
	}
}

func TestCatalogRejectsWrongFingerprintOrCapability(t *testing.T) {
	dataStore := &fakeStore{
		devices: map[string]model.Device{"client": {ID: "client", Fingerprint: "pinned", Access: "allowed"}},
	}
	service := New(dataStore, func() model.SelfDevice { return model.SelfDevice{ID: "host"} })

	if _, err := service.Catalog("client", "changed", "catalog:client", time.Now()); !errors.Is(err, ErrInvalidCatalogCapability) {
		t.Fatalf("expected fingerprint rejection, got %v", err)
	}
	if _, err := service.Catalog("client", "pinned", "wrong", time.Now()); !errors.Is(err, ErrInvalidCatalogCapability) {
		t.Fatalf("expected capability rejection, got %v", err)
	}
}
