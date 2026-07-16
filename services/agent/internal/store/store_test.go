package store

import (
	"errors"
	"path/filepath"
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
	printer := model.Printer{ID: StablePrinterID(self.ID, "Canon_G3010"), SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready", Capabilities: []string{"Color", "A4"}}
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
	stored.Address = "http://192.168.1.20:53843"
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
	rediscovery.Address = "http://192.168.1.99:53843"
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

func TestQueueLifecycle(t *testing.T) {
	s := openTestStore(t)
	self, err := s.EnsureSelf("Alex", "TEST-HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	job := model.Job{ID: "job_1", PrinterID: "printer_1", PrinterName: "Canon", OwnerDeviceID: self.ID, OwnerName: self.OwnerName, DocumentName: "invoice.pdf", Status: "queued", Copies: 1}
	if err := s.CreateJob(job); err != nil {
		t.Fatal(err)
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
