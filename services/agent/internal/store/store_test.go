package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relayprint/services/agent/internal/model"
)

func TestDeviceLivenessHidesStaleDiscoveryAndRetainsTrust(t *testing.T) {
	s := openTestStore(t)
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	devices := []model.Device{
		{ID: "dev_recent", OwnerName: "Recent", Status: "online", Access: "discovered", LastSeen: now.Add(-time.Minute).Format(time.RFC3339)},
		{ID: "dev_stale", OwnerName: "Stale", Status: "online", Access: "discovered", LastSeen: now.Add(-deviceOnlineTTL - time.Second).Format(time.RFC3339)},
		{ID: "dev_allowed", OwnerName: "Allowed", Status: "online", Access: "allowed", LastSeen: now.Add(-deviceOnlineTTL - time.Second).Format(time.RFC3339)},
	}
	for _, device := range devices {
		if err := s.UpsertDevice(device); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.devicesAt(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "dev_recent" || got[0].Status != "online" || got[1].ID != "dev_allowed" || got[1].Status != "offline" {
		t.Fatalf("unexpected device lifecycle: %#v", got)
	}
}

func TestPruneStaleDiscoveredPreservesPairedDevices(t *testing.T) {
	s := openTestStore(t)
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	devices := []model.Device{
		{ID: "dev_old_discovered", OwnerName: "Old", Status: "offline", Access: "discovered", LastSeen: now.Add(-staleDiscoveredRetention - time.Minute).Format(time.RFC3339)},
		{ID: "dev_recent_discovered", OwnerName: "Recent", Status: "online", Access: "discovered", LastSeen: now.Add(-time.Hour).Format(time.RFC3339)},
		{ID: "dev_old_allowed", OwnerName: "Trusted", Status: "offline", Access: "allowed", LastSeen: now.Add(-7 * 24 * time.Hour).Format(time.RFC3339)},
	}
	for _, device := range devices {
		if err := s.UpsertDevice(device); err != nil {
			t.Fatal(err)
		}
	}

	count, err := s.PruneStaleDiscovered(now)
	if err != nil || count != 1 {
		t.Fatalf("prune stale discovered: count=%d err=%v", count, err)
	}
	if _, err := s.Device("dev_old_discovered"); err == nil {
		t.Fatal("stale discovered device was retained")
	}
	for _, id := range []string{"dev_recent_discovered", "dev_old_allowed"} {
		if _, err := s.Device(id); err != nil {
			t.Fatalf("device %s was pruned: %v", id, err)
		}
	}
}

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "relayprint-test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSchemaMigrationsAreVersionedAndIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relayprint-migrations.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var applied int
	if err := first.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != len(schemaMigrations) {
		t.Fatalf("unexpected migration count: got %d want %d", applied, len(schemaMigrations))
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := Open(path)
	if err != nil {
		t.Fatalf("reopen migrated store: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if err := second.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != len(schemaMigrations) {
		t.Fatalf("reopen changed migration count: got %d want %d", applied, len(schemaMigrations))
	}
}

func TestEnsureSelfIsDurable(t *testing.T) {
	s := openTestStore(t)
	first, err := s.EnsureSelf("Alex", "TEST-HOST-01")
	if err != nil {
		t.Fatalf("ensure self: %v", err)
	}
	second, err := s.EnsureSelf("Changed default", "MAC-01")
	if err != nil {
		t.Fatalf("ensure self again: %v", err)
	}
	if first.ID != second.ID || first.Fingerprint != second.Fingerprint || first.PairingPIN != second.PairingPIN {
		t.Fatalf("device identity changed across reads: %#v %#v", first, second)
	}
	if first.OwnerName != "Alex" {
		t.Fatalf("unexpected owner: %q", first.OwnerName)
	}
}

func TestPairingPINIsSingleUseAndRateLimited(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	invalidPIN := "000000"
	if strings.ReplaceAll(self.PairingPIN, "-", "") == invalidPIN {
		invalidPIN = "111111"
	}
	for attempt := 1; attempt < pairingSourceLimit; attempt++ {
		if _, err := s.ConsumePairingPIN("192.168.1.22", invalidPIN, now); !errors.Is(err, ErrInvalidPairingPIN) {
			t.Fatalf("attempt %d returned %v", attempt, err)
		}
	}
	if _, err := s.ConsumePairingPIN("192.168.1.22", invalidPIN, now); !errors.Is(err, ErrPairingRateLimited) {
		t.Fatalf("source was not rate limited: %v", err)
	}
	if _, err := s.ConsumePairingPIN("192.168.1.22", self.PairingPIN, now); !errors.Is(err, ErrPairingRateLimited) {
		t.Fatalf("rate-limited source used the correct code: %v", err)
	}
	rotated, err := s.ConsumePairingPIN("192.168.1.23", self.PairingPIN, now)
	if err != nil || rotated == "" || rotated == self.PairingPIN {
		t.Fatalf("valid pairing code was not atomically rotated: pin=%q err=%v", rotated, err)
	}
	if _, err := s.ConsumePairingPIN("192.168.1.24", self.PairingPIN, now); !errors.Is(err, ErrInvalidPairingPIN) {
		t.Fatalf("consumed pairing code was reused: %v", err)
	}
}

func TestGlobalPairingLimitRequiresLocalRotation(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	invalidPIN := "000000"
	if strings.ReplaceAll(self.PairingPIN, "-", "") == invalidPIN {
		invalidPIN = "111111"
	}
	for source := 0; source < pairingGlobalLimit/pairingSourceLimit; source++ {
		for attempt := 1; attempt <= pairingSourceLimit; attempt++ {
			_, err := s.ConsumePairingPIN(fmt.Sprintf("192.168.1.%d", source+20), invalidPIN, now)
			if attempt < pairingSourceLimit && !errors.Is(err, ErrInvalidPairingPIN) {
				t.Fatalf("source %d attempt %d returned %v", source, attempt, err)
			}
			if attempt == pairingSourceLimit && !errors.Is(err, ErrPairingRateLimited) {
				t.Fatalf("source %d was not rate limited: %v", source, err)
			}
		}
	}
	if _, err := s.ConsumePairingPIN("192.168.1.99", self.PairingPIN, now); !errors.Is(err, ErrPairingRateLimited) {
		t.Fatalf("global limiter accepted a remote request: %v", err)
	}
	rotated, err := s.RotatePIN()
	if err != nil || rotated == "" || rotated == self.PairingPIN {
		t.Fatalf("local code rotation did not recover the global limiter: pin=%q err=%v", rotated, err)
	}
	if _, err := s.ConsumePairingPIN("192.168.1.99", rotated, now); err != nil {
		t.Fatalf("new code was rejected after local recovery: %v", err)
	}
	var limiterRows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pairing_rate_limits`).Scan(&limiterRows); err != nil || limiterRows != 0 {
		t.Fatalf("successful pairing kept limiter state: rows=%d err=%v", limiterRows, err)
	}
}

func TestRotatePINClearsPairingRateLimits(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	invalidPIN := "000000"
	if strings.ReplaceAll(self.PairingPIN, "-", "") == invalidPIN {
		invalidPIN = "111111"
	}
	for attempt := 0; attempt < pairingSourceLimit; attempt++ {
		_, _ = s.ConsumePairingPIN("192.168.1.22", invalidPIN, now)
	}
	rotated, err := s.RotatePIN()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumePairingPIN("192.168.1.22", rotated, now); err != nil {
		t.Fatalf("manual code rotation kept stale rate limits: %v", err)
	}
}

func TestStateCollectionsAreNeverNull(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Alex", "TEST-HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{ID: "printer_nil", SystemName: "Canon", DisplayName: "Canon", Status: "ready", Capabilities: nil}
	if err := s.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "dev_nil", OwnerName: "Peer", Hostname: "PEER", Status: "online", Access: "allowed", PrinterIDs: nil, LastSeen: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}

	state, err := s.State(self)
	if err != nil {
		t.Fatal(err)
	}
	if state.Printers[0].Capabilities == nil || state.Devices[0].PrinterIDs == nil {
		t.Fatalf("state contains null collections: %#v %#v", state.Printers[0], state.Devices[0])
	}
}

func TestPrinterSharingAndPermissions(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Alex", "TEST-HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: StablePrinterID(self.ID, "Canon_G3010"), SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready", Capabilities: []string{"Color", "A4"},
		PrintProfile: model.PrinterPrintProfile{Media: []model.MediaSize{{Name: "iso_a4_210x297mm", WidthMicrons: 210000, HeightMicrons: 297000}}, DefaultMedia: "iso_a4_210x297mm"},
	}
	stale := model.Printer{ID: StablePrinterID(self.ID, "Removed_Queue"), SystemName: "Removed_Queue", DisplayName: "Removed Queue", Status: "ready"}
	if err := s.ReplaceLocalPrinters(self, []model.Printer{printer, stale}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "dev_finance", OwnerName: "Finance", Hostname: "PC-01", IP: "192.168.1.5", Status: "online", Access: "discovered", PrinterIDs: []string{}, LastSeen: "2026-07-14T00:00:00Z"}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceAccess(device.ID, "allowed"); err == nil {
		t.Fatal("a discovered device gained access without completing pairing")
	}
	if err := s.CompleteDevicePairing(device.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	state, err := s.State(self)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Printers) != 1 || !state.Printers[0].Shared {
		t.Fatalf("shared printer not persisted: %#v", state.Printers)
	}
	if state.Printers[0].PrintProfile.DefaultMedia != "iso_a4_210x297mm" {
		t.Fatalf("printer print profile not persisted: %#v", state.Printers[0].PrintProfile)
	}
	if len(state.Devices) != 1 || state.Devices[0].Access != "allowed" {
		t.Fatalf("device permission not persisted: %#v", state.Devices)
	}
	token, err := s.EnsurePrinterGrant(printer.ID, device.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterShared(printer.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidatePrinterGrant(printer.ID, token); err == nil {
		t.Fatal("unsharing a printer must revoke existing capability grants")
	}
}

func TestRemotePrinterIdentityCannotMoveBetweenHosts(t *testing.T) {
	s := openTestStore(t)
	hostA := model.Device{ID: "host_a", OwnerName: "A", Hostname: "HOST-A", Address: "https://192.168.1.20:53843", Access: "allowed", Status: "online", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	hostB := model.Device{ID: "host_b", OwnerName: "B", Hostname: "HOST-B", Address: "https://192.168.1.30:53843", Access: "allowed", Status: "online", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	for _, device := range []model.Device{hostA, hostB} {
		if err := s.UpsertDevice(device); err != nil {
			t.Fatal(err)
		}
	}
	printer := model.Printer{ID: "shared_printer", DisplayName: "Office", Address: hostA.Address, IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/host_a/shared_printer", RemoteToken: "token-a", Status: "ready"}
	if err := s.UpsertRemotePrinters(hostA, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterSystemName(printer.ID, "RelayPrint_Office"); err != nil {
		t.Fatal(err)
	}
	stolen := printer
	stolen.Address = hostB.Address
	stolen.RemoteToken = "token-b"
	if err := s.UpsertRemotePrinters(hostB, []model.Printer{stolen}); !errors.Is(err, ErrPrinterIdentityConflict) {
		t.Fatalf("second host reused a printer identity: %v", err)
	}
	stored, err := s.Printer(printer.ID)
	if err != nil || stored.HostDeviceID != hostA.ID || stored.IPPURI != printer.IPPURI || stored.RemoteToken != printer.RemoteToken || stored.SystemName != "RelayPrint_Office" {
		t.Fatalf("printer ownership changed after conflict: %#v %v", stored, err)
	}
}

func TestRemotePrinterRefreshCannotRestoreBlockedDevice(t *testing.T) {
	s := openTestStore(t)
	device := model.Device{
		ID: "blocked_catalog_host", OwnerName: "Host", Hostname: "HOST-01",
		Address: "https://192.168.1.20:53843", Access: "allowed", Status: "online",
		LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: "blocked_catalog_printer", DisplayName: "Office", Address: device.Address,
		IPPURI:      "ipp://127.0.0.1:53845/ipp-bridge/blocked_catalog_host/blocked_catalog_printer",
		RemoteToken: "token-before-block", Status: "ready",
	}
	if err := s.UpsertRemotePrinters(device, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceAccess(device.ID, "blocked"); err != nil {
		t.Fatal(err)
	}

	stalePrinter := printer
	stalePrinter.DisplayName = "Attacker-controlled refresh"
	stalePrinter.RemoteToken = "token-after-block"
	if err := s.UpsertRemotePrinters(device, []model.Printer{stalePrinter}); !errors.Is(err, ErrDeviceNotAllowed) {
		t.Fatalf("blocked catalog refresh was accepted: %v", err)
	}
	storedDevice, err := s.Device(device.ID)
	if err != nil || storedDevice.Access != "blocked" {
		t.Fatalf("blocked device was restored by catalog persistence: %#v %v", storedDevice, err)
	}
	storedPrinter, err := s.Printer(printer.ID)
	if err != nil || storedPrinter.DisplayName != printer.DisplayName || storedPrinter.RemoteToken != printer.RemoteToken {
		t.Fatalf("blocked catalog refresh changed printer metadata: %#v %v", storedPrinter, err)
	}
}

func TestCatalogCapabilityBootstrapsFromLegacyPrinterGrant(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{ID: StablePrinterID(self.ID, "Canon"), SystemName: "Canon", DisplayName: "Canon", Status: "ready"}
	if err := s.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "legacy_client", OwnerName: "Client", Hostname: "CLIENT-01", Fingerprint: "AA:BB", Status: "online", Access: "discovered", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteDevicePairing(device.ID); err != nil {
		t.Fatal(err)
	}
	grant, err := s.EnsurePrinterGrant(printer.ID, device.ID)
	if err != nil {
		t.Fatal(err)
	}
	catalogToken, bootstrapped, err := s.AuthorizeDeviceCatalog(device.ID, grant)
	if err != nil || catalogToken == "" || !bootstrapped {
		t.Fatalf("legacy capability bootstrap failed: token=%q bootstrapped=%t err=%v", catalogToken, bootstrapped, err)
	}
	if _, _, err := s.AuthorizeDeviceCatalog(device.ID, "invalid"); err == nil {
		t.Fatal("invalid catalog capability was accepted")
	}
	stored, err := s.Device(device.ID)
	if err != nil || stored.CatalogToken != catalogToken {
		t.Fatalf("catalog capability was not persisted: %#v %v", stored, err)
	}
	stored.PrinterIDs = []string{printer.ID}
	stored.PublicKey = "trusted-public-key"
	stored.IP = "192.168.1.20"
	stored.Address = "https://192.168.1.20:53843"
	stored.LastSeen = "2026-07-14T00:00:00Z"
	if err := s.UpsertDevice(stored); err != nil {
		t.Fatal(err)
	}
	rediscovery := stored
	rediscovery.Access = "discovered"
	rediscovery.CatalogToken = ""
	rediscovery.PrinterIDs = []string{}
	rediscovery.Fingerprint = "CHANGED"
	rediscovery.PublicKey = "attacker-public-key"
	rediscovery.IP = "192.168.1.99"
	rediscovery.Address = "https://192.168.1.99:53843"
	rediscovery.LastSeen = time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	if err := s.UpsertDevice(rediscovery); err != nil {
		t.Fatal(err)
	}
	rediscovered, err := s.Device(device.ID)
	if err != nil || rediscovered.CatalogToken != catalogToken || rediscovered.Fingerprint != device.Fingerprint || rediscovered.PublicKey != stored.PublicKey || rediscovered.Address != stored.Address || rediscovered.LastSeen != stored.LastSeen || len(rediscovered.PrinterIDs) != 1 {
		t.Fatalf("discovery overwrote trusted relationship data: %#v %v", rediscovered, err)
	}
}

func TestLegacyPendingDeviceMigratesToDiscovered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relayprint-legacy.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "dev_legacy", OwnerName: "Legacy", Hostname: "PC-LEGACY", Status: "online", Access: "discovered", LastSeen: "2026-07-14T00:00:00Z"}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE devices SET access = 'pending' WHERE id = ?`, device.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	migrated, err := s.Device(device.ID)
	if err != nil {
		t.Fatal(err)
	}
	if migrated.Access != "discovered" {
		t.Fatalf("legacy pending device was not migrated: %#v", migrated)
	}
}

func TestSensitiveValuesAreEncryptedAtRest(t *testing.T) {
	t.Setenv("RELAYPRINT_SECRET_BACKEND", "file")
	s := openTestStore(t)
	self, err := s.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{ID: "local_secure", SystemName: "Canon", DisplayName: "Canon", Status: "ready"}
	if err := s.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "client_secure", OwnerName: "Client", Hostname: "CLIENT", Access: "discovered", Status: "online", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteDevicePairing(device.ID); err != nil {
		t.Fatal(err)
	}
	grant, err := s.EnsurePrinterGrant(printer.ID, device.ID)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := s.EnsureDeviceCatalogToken(device.ID)
	if err != nil {
		t.Fatal(err)
	}

	var privateCiphertext, grantCiphertext, catalogCiphertext string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key = 'identity_private'`).Scan(&privateCiphertext); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT token FROM printer_grants WHERE printer_id = ? AND device_id = ?`, printer.ID, device.ID).Scan(&grantCiphertext); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT catalog_token FROM devices WHERE id = ?`, device.ID).Scan(&catalogCiphertext); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"identity private key": privateCiphertext, "printer grant": grantCiphertext, "catalog token": catalogCiphertext} {
		if !strings.HasPrefix(value, secretPrefix) {
			t.Fatalf("%s was stored without encryption: %q", name, value)
		}
	}
	if grantCiphertext == grant || catalogCiphertext == catalog {
		t.Fatal("plaintext capability was stored in SQLite")
	}
}

func TestSecretInputsTreatReservedPrefixAsOpaque(t *testing.T) {
	t.Setenv("RELAYPRINT_SECRET_BACKEND", "file")
	s := openTestStore(t)
	token := secretPrefix + "host-controlled-token"
	device := model.Device{
		ID: "host_reserved_prefix", OwnerName: "Host", Hostname: "HOST-01", Address: "https://192.168.1.20:53843",
		CatalogToken: token, Access: "allowed", Status: "online", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: "printer_reserved_prefix", DisplayName: "Office", Address: device.Address,
		IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/host_reserved_prefix/printer_reserved_prefix", RemoteToken: token, Status: "ready",
	}
	if err := s.UpsertRemotePrinters(device, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}

	storedDevice, err := s.Device(device.ID)
	if err != nil || storedDevice.CatalogToken != token {
		t.Fatalf("reserved-prefix catalog token was not preserved as opaque data: %#v %v", storedDevice, err)
	}
	storedPrinter, err := s.Printer(printer.ID)
	if err != nil || storedPrinter.RemoteToken != token {
		t.Fatalf("reserved-prefix printer token was not preserved as opaque data: %#v %v", storedPrinter, err)
	}
	var catalogCiphertext, printerCiphertext string
	if err := s.db.QueryRow(`SELECT catalog_token FROM devices WHERE id = ?`, device.ID).Scan(&catalogCiphertext); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT remote_token FROM printers WHERE id = ?`, printer.ID).Scan(&printerCiphertext); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"catalog token": catalogCiphertext, "printer token": printerCiphertext} {
		if value == token || !strings.HasPrefix(value, secretPrefix) {
			t.Fatalf("%s was not sealed as a fresh envelope: %q", name, value)
		}
	}
}

func TestSecretMigrationRepairsMalformedEnvelope(t *testing.T) {
	t.Setenv("RELAYPRINT_SECRET_BACKEND", "file")
	path := filepath.Join(t.TempDir(), "relayprint-secret-migration.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	validDevice := model.Device{ID: "host_valid_envelope", CatalogToken: "valid-token", Access: "allowed", Status: "online", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertDevice(validDevice); err != nil {
		t.Fatal(err)
	}
	var validCiphertext string
	if err := s.db.QueryRow(`SELECT catalog_token FROM devices WHERE id = ?`, validDevice.ID).Scan(&validCiphertext); err != nil {
		t.Fatal(err)
	}
	malformed := secretPrefix + "not-a-valid-envelope"
	brokenDevice := model.Device{
		ID: "host_broken_envelope", OwnerName: "Host", Hostname: "HOST-02", Address: "https://192.168.1.21:53843",
		Access: "allowed", Status: "online", LastSeen: time.Now().UTC().Format(time.RFC3339),
	}
	if err := s.UpsertDevice(brokenDevice); err != nil {
		t.Fatal(err)
	}
	brokenPrinter := model.Printer{
		ID: "printer_broken_envelope", DisplayName: "Office", Address: brokenDevice.Address,
		IPPURI: "ipp://127.0.0.1:53845/ipp-bridge/host_broken_envelope/printer_broken_envelope", RemoteToken: "initial-token", Status: "ready",
	}
	if err := s.UpsertRemotePrinters(brokenDevice, []model.Printer{brokenPrinter}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE devices SET catalog_token = ? WHERE id = ?`, malformed, brokenDevice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE printers SET remote_token = ? WHERE id = ?`, malformed, brokenPrinter.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	repairedDevice, err := s.Device(brokenDevice.ID)
	if err != nil || repairedDevice.CatalogToken != malformed {
		t.Fatalf("malformed catalog envelope was not recovered: %#v %v", repairedDevice, err)
	}
	repairedPrinter, err := s.Printer(brokenPrinter.ID)
	if err != nil || repairedPrinter.RemoteToken != malformed {
		t.Fatalf("malformed printer envelope was not recovered: %#v %v", repairedPrinter, err)
	}
	var reopenedValidCiphertext, repairedCiphertext string
	if err := s.db.QueryRow(`SELECT catalog_token FROM devices WHERE id = ?`, validDevice.ID).Scan(&reopenedValidCiphertext); err != nil {
		t.Fatal(err)
	}
	if reopenedValidCiphertext != validCiphertext {
		t.Fatal("valid secret envelope was encrypted a second time during migration")
	}
	if err := s.db.QueryRow(`SELECT catalog_token FROM devices WHERE id = ?`, brokenDevice.ID).Scan(&repairedCiphertext); err != nil {
		t.Fatal(err)
	}
	if repairedCiphertext == malformed || !strings.HasPrefix(repairedCiphertext, secretPrefix) {
		t.Fatalf("malformed envelope was not replaced with a sealed value: %q", repairedCiphertext)
	}
}

func TestProtocolUpgradeRequiresPairingAgain(t *testing.T) {
	t.Setenv("RELAYPRINT_SECRET_BACKEND", "file")
	path := filepath.Join(t.TempDir(), "relayprint-upgrade.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	self, err := s.EnsureSelf("Client", "CLIENT-01")
	if err != nil {
		t.Fatal(err)
	}
	oldPIN := self.PairingPIN
	device := model.Device{ID: "host_old", OwnerName: "Host", Hostname: "HOST-01", Address: "http://192.168.1.20:53843", Fingerprint: "AA:BB", Access: "discovered", Status: "online", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteDevicePairing(device.ID); err != nil {
		t.Fatal(err)
	}
	device.Access = "allowed"
	device.CatalogToken = "old-catalog-token"
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	remote := model.Printer{ID: "old_remote", DisplayName: "Old Remote", Address: device.Address, IPPURI: "ipp://192.168.1.20:53843/ipp/old_remote/old-printer-token", RemoteToken: "old-printer-token", Status: "ready"}
	if err := s.UpsertRemotePrinters(device, []model.Printer{remote}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterSystemName(remote.ID, "RelayPrint_Old"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE settings SET value = '2' WHERE key = 'lan_protocol_version'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	upgraded, err := s.Device(device.ID)
	if err != nil || upgraded.Access != "discovered" || upgraded.Address != "" || upgraded.CatalogToken != "" {
		t.Fatalf("old pairing survived protocol upgrade: %#v %v", upgraded, err)
	}
	upgradedPrinter, err := s.Printer(remote.ID)
	if err != nil || upgradedPrinter.SystemName != "RelayPrint_Old" || upgradedPrinter.IPPURI != "" || upgradedPrinter.RemoteToken != "" || upgradedPrinter.Shared {
		t.Fatalf("old remote capability survived protocol upgrade: %#v %v", upgradedPrinter, err)
	}
	newSelf, err := s.EnsureSelf("Client", "CLIENT-01")
	if err != nil || newSelf.PairingPIN == oldPIN {
		t.Fatalf("pairing code was not rotated during protocol upgrade: %#v %v", newSelf, err)
	}
}

func TestMigrationRevokesLegacyGrantForBlockedDevice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relayprint-legacy-grant.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	self, err := s.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{ID: "legacy_printer", SystemName: "Canon", DisplayName: "Canon", Status: "ready"}
	if err := s.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "legacy_blocked", OwnerName: "Client", Hostname: "CLIENT", Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	token, err := s.EnsurePrinterGrant(printer.ID, device.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE devices SET access = 'blocked' WHERE id = ?`, device.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.ValidatePrinterGrant(printer.ID, token); err == nil {
		t.Fatal("migration kept a blocked device grant active")
	}
	var revoked bool
	if err := s.db.QueryRow(`SELECT revoked FROM printer_grants WHERE printer_id = ? AND device_id = ?`, printer.ID, device.ID).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("legacy grant was not revoked: revoked=%t err=%v", revoked, err)
	}
}

func TestQueueLifecycle(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Alex", "TEST-HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	job := model.Job{
		ID: "job_1", PrinterID: "printer_1", PrinterName: "Canon", OwnerDeviceID: self.ID, OwnerName: self.OwnerName, DocumentName: "invoice.pdf", Status: "queued", Copies: 1,
		PrintTicket: model.PrintTicket{MediaName: "iso_a4_210x297mm", WidthMicrons: 210000, HeightMicrons: 297000, Orientation: 4, Sides: "one-sided", ColorMode: "color", Quality: 4, ResolutionDPI: 300},
	}
	if err := s.CreateJob(job); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Job(job.ID)
	if err != nil || stored.PrintTicket != job.PrintTicket {
		t.Fatalf("print ticket did not survive storage: got=%#v want=%#v err=%v", stored.PrintTicket, job.PrintTicket, err)
	}
	if err := s.UpdateJobStatus(job.ID, "printing", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelJob(job.ID); err != nil {
		t.Fatal(err)
	}
	state, err := s.State(self)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Jobs) != 1 || state.Jobs[0].Status != "cancelled" {
		t.Fatalf("unexpected queue state: %#v", state.Jobs)
	}
}

func TestQueuePositionsAndDevicePrivacy(t *testing.T) {
	s := openTestStore(t)
	jobs := []model.Job{
		{ID: "job_1", PrinterID: "printer_1", PrinterName: "Canon", OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "a.pdf", Status: "queued"},
		{ID: "job_2", PrinterID: "printer_1", PrinterName: "Canon", OwnerDeviceID: "device_b", OwnerName: "B", DocumentName: "b.pdf", Status: "queued"},
		{ID: "job_3", PrinterID: "printer_1", PrinterName: "Canon", OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "c.pdf", Status: "queued"},
	}
	for _, job := range jobs {
		if err := s.CreateJob(job); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpdateJobStatus("job_1", "completed", ""); err != nil {
		t.Fatal(err)
	}
	second, err := s.Job("job_2")
	if err != nil {
		t.Fatal(err)
	}
	third, err := s.Job("job_3")
	if err != nil {
		t.Fatal(err)
	}
	if second.Position != 1 || third.Position != 2 {
		t.Fatalf("queue positions were not recomputed: second=%d third=%d", second.Position, third.Position)
	}
	privateJobs, err := s.JobsForDevice("printer_1", "device_a")
	if err != nil {
		t.Fatal(err)
	}
	if len(privateJobs) != 2 {
		t.Fatalf("device queue leaked or omitted jobs: %#v", privateJobs)
	}
	for _, job := range privateJobs {
		if job.OwnerDeviceID != "device_a" {
			t.Fatalf("device queue leaked another owner's job: %#v", job)
		}
	}
}

func TestCreateJobLimitedEnforcesQuotaInsideTransaction(t *testing.T) {
	s := openTestStore(t)
	first := model.Job{ID: "job_1", PrinterID: "printer_1", PrinterName: "Canon", OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "a.pdf", Status: "queued"}
	if err := s.CreateJobLimited(first, 1); err != nil {
		t.Fatal(err)
	}
	second := first
	second.ID = "job_2"
	if err := s.CreateJobLimited(second, 1); !errors.Is(err, ErrActiveJobLimit) {
		t.Fatalf("expected active job quota error, got %v", err)
	}
}

func TestRevokedGrantCannotAdmitOrAttachDocument(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{ID: "printer_authorized", SystemName: "Canon", DisplayName: "Canon", Status: "ready"}
	if err := s.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "device_authorized", OwnerName: "Client", Hostname: "CLIENT", Status: "online", Access: "discovered", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteDevicePairing(device.ID); err != nil {
		t.Fatal(err)
	}
	token, err := s.EnsurePrinterGrant(printer.ID, device.ID)
	if err != nil {
		t.Fatal(err)
	}
	held := model.Job{ID: "held_authorized", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: device.ID, OwnerName: device.OwnerName, DocumentName: "held.pdf", Status: "held"}
	if err := s.CreateJobLimitedAuthorized(held, 10, token); err != nil {
		t.Fatalf("active grant was rejected: %v", err)
	}
	if err := s.SetDeviceAccess(device.ID, "blocked"); err != nil {
		t.Fatal(err)
	}
	queued := held
	queued.ID = "queued_after_revoke"
	queued.Status = "queued"
	if err := s.CreateJobLimitedAuthorized(queued, 10, token); !errors.Is(err, ErrPrinterGrantInvalid) {
		t.Fatalf("revoked grant admitted a job: %v", err)
	}
	if err := s.AttachJobDocumentAuthorized(held.ID, "/spool/document.pdf", printer.ID, device.ID, token); !errors.Is(err, ErrPrinterGrantInvalid) {
		t.Fatalf("revoked grant attached a document: %v", err)
	}
}

func TestBlockedDeviceCannotUseInconsistentActiveGrant(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{ID: "printer_inconsistent", SystemName: "Canon", DisplayName: "Canon", Status: "ready"}
	if err := s.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	device := model.Device{ID: "device_inconsistent", OwnerName: "Client", Hostname: "CLIENT", Status: "online", Access: "allowed", LastSeen: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertDevice(device); err != nil {
		t.Fatal(err)
	}
	token, err := s.EnsurePrinterGrant(printer.ID, device.ID)
	if err != nil {
		t.Fatal(err)
	}
	held := model.Job{ID: "held_inconsistent", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: device.ID, OwnerName: device.OwnerName, DocumentName: "held.pdf", Status: "held"}
	if err := s.CreateJobLimitedAuthorized(held, 10, token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE devices SET access = 'blocked' WHERE id = ?`, device.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ValidatePrinterGrant(printer.ID, token); err == nil {
		t.Fatal("blocked device retained a directly validated grant")
	}
	queued := held
	queued.ID = "queued_inconsistent"
	queued.Status = "queued"
	if err := s.CreateJobLimitedAuthorized(queued, 10, token); !errors.Is(err, ErrPrinterGrantInvalid) {
		t.Fatalf("blocked device admitted a job through an active grant: %v", err)
	}
	if err := s.AttachJobDocumentAuthorized(held.ID, "/spool/document.pdf", printer.ID, device.ID, token); !errors.Is(err, ErrPrinterGrantInvalid) {
		t.Fatalf("blocked device attached a document through an active grant: %v", err)
	}
	selfToken, err := s.EnsurePrinterGrant(printer.ID, self.ID)
	if err != nil {
		t.Fatal(err)
	}
	if validated, err := s.ValidatePrinterGrant(printer.ID, selfToken); err != nil || validated != self.ID {
		t.Fatalf("host self-grant was rejected: device=%q err=%v", validated, err)
	}
}

func TestConditionalJobTransitionDoesNotOverwriteCancellation(t *testing.T) {
	s := openTestStore(t)
	job := model.Job{ID: "job_transition", PrinterID: "printer_1", PrinterName: "Canon", OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "a.pdf", Status: "queued"}
	if err := s.CreateJob(job); err != nil {
		t.Fatal(err)
	}
	changed, err := s.UpdateJobStatusIfCurrent(job.ID, "queued", "cancelling", "")
	if err != nil || !changed {
		t.Fatalf("cancellation transition failed: changed=%t err=%v", changed, err)
	}
	changed, err = s.UpdateJobStatusIfCurrent(job.ID, "queued", "completed", "")
	if err != nil || changed {
		t.Fatalf("stale completion overwrote cancellation: changed=%t err=%v", changed, err)
	}
	stored, err := s.Job(job.ID)
	if err != nil || stored.Status != "cancelling" {
		t.Fatalf("unexpected job state: %#v %v", stored, err)
	}
}
