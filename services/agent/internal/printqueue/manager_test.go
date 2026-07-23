package printqueue

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/platform"
	"relayprint/services/agent/internal/store"
)

type mockSystem struct {
	cancelledSystem string
	cancelledJob    string
	cancelErr       error
	printedTicket   model.PrintTicket
}

func (m *mockSystem) ListPrinters(string) ([]model.Printer, error)           { return nil, nil }
func (m *mockSystem) InstallRemote(string, string) (string, error)           { return "", nil }
func (m *mockSystem) ReconfigureRemote(string, string, string, string) error { return nil }
func (m *mockSystem) RemoveRemote(string) error                              { return nil }
func (m *mockSystem) IsInstalled(string) (bool, error)                       { return true, nil }
func (m *mockSystem) OpenPrinterSettings() error                             { return nil }
func (m *mockSystem) Print(_ string, _ string, _ int, ticket model.PrintTicket) (string, error) {
	m.printedTicket = ticket
	return "native-42", nil
}
func (m *mockSystem) JobStatus(string, string) (platform.JobState, error) {
	return platform.JobState{Status: "completed"}, nil
}
func (m *mockSystem) Cancel(systemName, nativeJobID string) error {
	m.cancelledSystem = systemName
	m.cancelledJob = nativeJobID
	return m.cancelErr
}

func TestRunTracksNativeJobUntilCompletion(t *testing.T) {
	manager, dataStore, printer, spoolDir := setupManager(t)
	filePath := filepath.Join(spoolDir, "document.pdf")
	if err := os.WriteFile(filePath, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	ticket := model.PrintTicket{MediaName: "iso_a4_210x297mm", WidthMicrons: 210000, HeightMicrons: 297000, Orientation: 3, Sides: "one-sided", ColorMode: "color", Quality: 4, ResolutionDPI: 300}
	job := model.Job{ID: "job_1", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "document.pdf", FilePath: filePath, Status: "queued", PrintTicket: ticket}
	if err := dataStore.CreateJob(job); err != nil {
		t.Fatal(err)
	}

	manager.Run(job.ID, printer, filePath, 1)
	stored, err := dataStore.Job(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "completed" || stored.NativeJobID != "native-42" || stored.Position != 0 {
		t.Fatalf("unexpected completed job: %#v", stored)
	}
	if manager.system.(*mockSystem).printedTicket != ticket {
		t.Fatalf("persisted print ticket was not sent to the OS: %#v", manager.system.(*mockSystem).printedTicket)
	}
	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Fatalf("spool file was not removed: %v", err)
	}
}

func TestCancelUsesNativePrinterQueue(t *testing.T) {
	manager, dataStore, printer, _ := setupManager(t)
	job := model.Job{ID: "job_2", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "document.pdf", Status: "queued"}
	if err := dataStore.CreateJob(job); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetNativeJob(job.ID, "native-99", "printing"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Cancel(job.ID, "device_a", false); err != nil {
		t.Fatal(err)
	}
	system := manager.system.(*mockSystem)
	if system.cancelledSystem != printer.SystemName || system.cancelledJob != "native-99" {
		t.Fatalf("native cancellation was not forwarded: %#v", system)
	}
	stored, err := dataStore.Job(job.ID)
	if err != nil || stored.Status != "cancelled" {
		t.Fatalf("job was not marked cancelled: %#v %v", stored, err)
	}
}

func TestCancelFailureRestoresRetryableJobStatus(t *testing.T) {
	manager, dataStore, printer, _ := setupManager(t)
	job := model.Job{ID: "job_3", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "document.pdf", Status: "queued"}
	if err := dataStore.CreateJob(job); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetNativeJob(job.ID, "native-100", "printing"); err != nil {
		t.Fatal(err)
	}
	manager.system.(*mockSystem).cancelErr = errors.New("spooler rejected cancellation")
	err := manager.Cancel(job.ID, "device_a", false)
	var nativeErr *NativeCancelError
	if !errors.As(err, &nativeErr) {
		t.Fatalf("native cancellation error was not classified: %v", err)
	}
	stored, getErr := dataStore.Job(job.ID)
	if getErr != nil || stored.Status != "printing" || stored.Error == "" {
		t.Fatalf("job was not restored for retry: %#v %v", stored, getErr)
	}
}

func TestCancelDoesNotDeleteFilesOutsideSpool(t *testing.T) {
	manager, dataStore, printer, _ := setupManager(t)
	outside := filepath.Join(t.TempDir(), "outside.pdf")
	if err := os.WriteFile(outside, []byte("do not delete"), 0o600); err != nil {
		t.Fatal(err)
	}
	job := model.Job{ID: "job_outside", PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "outside.pdf", FilePath: outside, Status: "queued"}
	if err := dataStore.CreateJob(job); err != nil {
		t.Fatal(err)
	}
	if err := manager.Cancel(job.ID, "device_a", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("queue cleanup deleted an unowned file: %v", err)
	}
}

func TestResolveOwnedFileRejectsSymlinkEscape(t *testing.T) {
	_, _, _, spoolDir := setupManager(t)
	outside := filepath.Join(t.TempDir(), "outside.pdf")
	if err := os.WriteFile(outside, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(spoolDir, "linked.pdf")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveOwnedFile(spoolDir, link); err == nil {
		t.Fatal("spool symlink escaped the owned directory")
	}
}

func setupManager(t *testing.T) (*Manager, *store.Store, model.Printer, string) {
	t.Helper()
	dataStore, err := store.Open(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataStore.Close() })
	self, err := dataStore.EnsureSelf("Host", "HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{ID: "printer_1", SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready"}
	if err := dataStore.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	spoolDir := filepath.Join(t.TempDir(), "spool")
	if err := os.MkdirAll(spoolDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return New(dataStore, &mockSystem{}, spoolDir), dataStore, printer, spoolDir
}
