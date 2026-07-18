package jobservice

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/printqueue"
)

const (
	maxActiveJobs = 10
	maxFileSize   = 100 * 1024 * 1024
)

var (
	ErrPrinterNotFound = errors.New("printer not found")
	ErrFileRequired    = errors.New("file path is required")
	ErrFileOwnership   = errors.New("print file must be an agent-owned spool file")
	ErrFileInvalid     = errors.New("print file is not a readable regular file")
	ErrFileTooLarge    = errors.New("print file exceeds 100 MB")
)

type Store interface {
	Printer(string) (model.Printer, error)
	CreateJobLimited(model.Job, int) error
	State(model.SelfDevice) (model.State, error)
}

type Queue interface {
	Run(string, model.Printer, string, int)
}

type Input struct {
	PrinterID    string
	DocumentName string
	FilePath     string
	Copies       int
}

type Service struct {
	store    Store
	queue    Queue
	self     func() model.SelfDevice
	spoolDir string
}

func New(dataStore Store, queue Queue, self func() model.SelfDevice, spoolDir string) *Service {
	return &Service{store: dataStore, queue: queue, self: self, spoolDir: spoolDir}
}

func (s *Service) Submit(input Input) (model.State, model.Job, error) {
	printer, err := s.store.Printer(input.PrinterID)
	if err != nil {
		return model.State{}, model.Job{}, ErrPrinterNotFound
	}
	if input.FilePath == "" {
		return model.State{}, model.Job{}, ErrFileRequired
	}
	ownedPath, err := printqueue.ResolveOwnedFile(s.spoolDir, input.FilePath)
	if err != nil {
		return model.State{}, model.Job{}, ErrFileOwnership
	}
	info, err := os.Stat(ownedPath)
	if err != nil || !info.Mode().IsRegular() {
		return model.State{}, model.Job{}, ErrFileInvalid
	}
	if info.Size() > maxFileSize {
		return model.State{}, model.Job{}, ErrFileTooLarge
	}
	documentName := strings.TrimSpace(input.DocumentName)
	if documentName == "" {
		documentName = filepath.Base(ownedPath)
	}
	self := s.self()
	job := model.Job{
		PrinterID: printer.ID, PrinterName: printer.DisplayName,
		OwnerDeviceID: self.ID, OwnerName: self.OwnerName,
		DocumentName: documentName, FilePath: ownedPath,
		Copies: input.Copies, Status: "queued",
	}
	job.ID, err = identity.RandomID("job")
	if err != nil {
		return model.State{}, model.Job{}, err
	}
	if err := s.store.CreateJobLimited(job, maxActiveJobs); err != nil {
		return model.State{}, model.Job{}, err
	}
	log.Printf("event=job_created job_id=%s printer_id=%s source=%s copies=%d", job.ID, printer.ID, printer.Source, job.Copies)
	go s.queue.Run(job.ID, printer, ownedPath, input.Copies)
	state, err := s.store.State(self)
	if err != nil {
		return model.State{}, model.Job{}, err
	}
	return state, job, nil
}
