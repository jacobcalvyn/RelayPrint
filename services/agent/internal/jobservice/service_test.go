package jobservice

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"relayprint/services/agent/internal/model"
)

type fakeStore struct {
	printer model.Printer
	job     model.Job
}

func (f *fakeStore) Printer(id string) (model.Printer, error) {
	if id != f.printer.ID {
		return model.Printer{}, errors.New("missing")
	}
	return f.printer, nil
}

func (f *fakeStore) CreateJobLimited(job model.Job, _ int) error {
	f.job = job
	return nil
}

func (f *fakeStore) State(self model.SelfDevice) (model.State, error) {
	return model.State{Self: self, Jobs: []model.Job{f.job}}, nil
}

type queuedJob struct {
	id       string
	filePath string
}

type fakeQueue struct {
	jobs chan queuedJob
}

func (f *fakeQueue) Run(id string, _ model.Printer, filePath string, _ int) {
	f.jobs <- queuedJob{id: id, filePath: filePath}
}

func TestSubmitAcceptsOnlyOwnedSpoolFiles(t *testing.T) {
	spoolDir := t.TempDir()
	filePath := filepath.Join(spoolDir, "document.pdf")
	if err := os.WriteFile(filePath, []byte("pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataStore := &fakeStore{printer: model.Printer{ID: "printer", DisplayName: "Printer", Source: "local"}}
	queue := &fakeQueue{jobs: make(chan queuedJob, 1)}
	service := New(dataStore, queue, func() model.SelfDevice {
		return model.SelfDevice{ID: "client", OwnerName: "Client Owner"}
	}, spoolDir)

	state, job, err := service.Submit(Input{PrinterID: "printer", FilePath: filePath, Copies: 2})
	if err != nil {
		t.Fatal(err)
	}
	if job.DocumentName != "document.pdf" || job.OwnerDeviceID != "client" || len(state.Jobs) != 1 {
		t.Fatalf("unexpected submitted job: %+v state=%+v", job, state)
	}
	select {
	case queued := <-queue.jobs:
		expectedPath, err := filepath.EvalSymlinks(filePath)
		if err != nil {
			t.Fatal(err)
		}
		if queued.id != job.ID || queued.filePath != expectedPath {
			t.Fatalf("unexpected queued job: %+v", queued)
		}
	case <-time.After(time.Second):
		t.Fatal("job was not dispatched")
	}

	outside := filepath.Join(t.TempDir(), "outside.pdf")
	if err := os.WriteFile(outside, []byte("pdf"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Submit(Input{PrinterID: "printer", FilePath: outside}); !errors.Is(err, ErrFileOwnership) {
		t.Fatalf("expected ownership rejection, got %v", err)
	}
}
