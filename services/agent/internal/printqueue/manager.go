package printqueue

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/platform"
	"relayprint/services/agent/internal/store"
)

const monitorTimeout = 10 * time.Minute

var (
	ErrJobNotFound  = errors.New("print job not found")
	ErrJobNotActive = errors.New("print job is not active")
)

type NativeCancelError struct {
	Err error
}

func (e *NativeCancelError) Error() string {
	return "Printer host could not confirm cancellation; the document may still print"
}

func (e *NativeCancelError) Unwrap() error { return e.Err }

type Manager struct {
	store    *store.Store
	system   platform.System
	spoolDir string
}

func New(dataStore *store.Store, system platform.System, spoolDir string) *Manager {
	return &Manager{store: dataStore, system: system, spoolDir: spoolDir}
}

// ResolveOwnedFile returns the canonical path only when it is a regular file
// beneath RelayPrint's private spool directory.
func ResolveOwnedFile(spoolDir, candidate string) (string, error) {
	root, err := filepath.EvalSymlinks(spoolDir)
	if err != nil {
		return "", fmt.Errorf("resolve spool directory: %w", err)
	}
	path, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve spool file: %w", err)
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("print file is outside the RelayPrint spool directory")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("print file is not a regular spool file")
	}
	return path, nil
}

func (m *Manager) cleanup(filePath string) {
	owned, err := ResolveOwnedFile(m.spoolDir, filePath)
	if err == nil {
		_ = os.Remove(owned)
	}
}

func (m *Manager) Run(jobID string, printer model.Printer, filePath string, copies int) {
	job, err := m.store.Job(jobID)
	if err != nil || isCancellationStatus(job.Status) {
		m.cleanup(filePath)
		return
	}

	size := int64(0)
	if info, statErr := os.Stat(filePath); statErr == nil {
		size = info.Size()
	}
	started := time.Now()
	log.Printf("event=print_submission_started job_id=%s printer_id=%s format=%s bytes=%d copies=%d media=%s orientation=%d sides=%s color=%s resolution_dpi=%d", jobID, printer.ID, filepath.Ext(filePath), size, copies, job.PrintTicket.MediaName, job.PrintTicket.Orientation, job.PrintTicket.Sides, job.PrintTicket.ColorMode, job.PrintTicket.ResolutionDPI)
	nativeJobID, err := m.system.Print(printer.SystemName, filePath, copies, job.PrintTicket)
	if err != nil {
		current, currentErr := m.store.Job(jobID)
		if currentErr == nil && !isCancellationStatus(current.Status) {
			_, _ = m.store.UpdateJobStatusIfCurrent(jobID, current.Status, "failed", err.Error())
			log.Printf("event=job_failed job_id=%s printer_id=%s reason=system_print_error duration_ms=%d", jobID, printer.ID, time.Since(started).Milliseconds())
		}
		m.cleanup(filePath)
		return
	}

	job, err = m.store.Job(jobID)
	if err != nil {
		m.cleanup(filePath)
		return
	}
	if isCancellationStatus(job.Status) {
		if nativeJobID != "" {
			_ = m.system.Cancel(printer.SystemName, nativeJobID)
		}
		if job.Status == "cancelling" {
			_, _ = m.store.UpdateJobStatusIfCurrent(jobID, "cancelling", "cancelled", "")
		}
		m.cleanup(filePath)
		return
	}
	if nativeJobID == "" {
		_, _ = m.store.UpdateJobStatusIfCurrent(jobID, job.Status, "failed", "native spooler job was not detected")
		m.cleanup(filePath)
		log.Printf("event=job_failed job_id=%s printer_id=%s reason=native_job_missing duration_ms=%d", jobID, printer.ID, time.Since(started).Milliseconds())
		return
	}
	updated, err := m.store.SetNativeJobIfCurrent(jobID, job.Status, nativeJobID, "printing")
	if err != nil || !updated {
		current, currentErr := m.store.Job(jobID)
		if currentErr == nil && isCancellationStatus(current.Status) {
			_ = m.system.Cancel(printer.SystemName, nativeJobID)
			if current.Status == "cancelling" {
				_, _ = m.store.UpdateJobStatusIfCurrent(jobID, "cancelling", "cancelled", "")
			}
		}
		m.cleanup(filePath)
		return
	}
	log.Printf("event=native_job_detected job_id=%s printer_id=%s native_job_id=%s duration_ms=%d", jobID, printer.ID, nativeJobID, time.Since(started).Milliseconds())

	deadline := time.Now().Add(monitorTimeout)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		current, err := m.store.Job(jobID)
		if err != nil || current.Status == "cancelled" {
			m.cleanup(filePath)
			return
		}
		if current.Status == "cancelling" {
			<-ticker.C
			continue
		}
		state, statusErr := m.system.JobStatus(printer.SystemName, nativeJobID)
		if statusErr == nil && !state.Active {
			changed, _ := m.store.UpdateJobStatusIfCurrent(jobID, current.Status, "completed", "")
			if changed {
				m.cleanup(filePath)
				log.Printf("event=job_completed job_id=%s printer_id=%s native_job_id=%s duration_ms=%d", jobID, printer.ID, nativeJobID, time.Since(started).Milliseconds())
				return
			}
		}
		if statusErr == nil && state.Active && state.Status != "" && (state.Status != current.Status || state.ErrorMessage != current.Error) {
			changed, _ := m.store.UpdateJobStatusIfCurrent(jobID, current.Status, state.Status, state.ErrorMessage)
			if changed {
				log.Printf("event=native_job_status job_id=%s printer_id=%s native_job_id=%s status=%s has_error=%t", jobID, printer.ID, nativeJobID, state.Status, state.ErrorMessage != "")
			}
		} else if statusErr != nil {
			log.Printf("event=native_job_status_failed job_id=%s printer_id=%s native_job_id=%s reason=query_error", jobID, printer.ID, nativeJobID)
		}
		if time.Now().After(deadline) {
			changed, _ := m.store.UpdateJobStatusIfCurrent(jobID, current.Status, "unknown", "native spooler status timed out")
			if changed {
				m.cleanup(filePath)
				log.Printf("event=job_status_unknown job_id=%s printer_id=%s native_job_id=%s", jobID, printer.ID, nativeJobID)
				return
			}
		}
		<-ticker.C
	}
}

func (m *Manager) Cancel(jobID, ownerDeviceID string, admin bool) error {
	for attempt := 0; attempt < 3; attempt++ {
		job, err := m.store.Job(jobID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrJobNotFound
		}
		if err != nil {
			return err
		}
		if !admin && job.OwnerDeviceID != ownerDeviceID {
			return ErrJobNotFound
		}
		if job.Status == "cancelled" {
			return nil
		}
		if !isActiveStatus(job.Status) {
			return fmt.Errorf("%w: current status is %s", ErrJobNotActive, job.Status)
		}

		previousStatus := job.Status
		changed, err := m.store.UpdateJobStatusIfCurrent(job.ID, previousStatus, "cancelling", "")
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		log.Printf("event=job_cancel_requested job_id=%s printer_id=%s native_job=%t", job.ID, job.PrinterID, job.NativeJobID != "")

		if job.NativeJobID != "" {
			printer, err := m.store.Printer(job.PrinterID)
			if err != nil {
				_, _ = m.store.UpdateJobStatusIfCurrent(job.ID, "cancelling", previousStatus, err.Error())
				return err
			}
			if err := m.system.Cancel(printer.SystemName, job.NativeJobID); err != nil {
				_, _ = m.store.UpdateJobStatusIfCurrent(job.ID, "cancelling", previousStatus, "native cancellation failed")
				log.Printf("event=native_cancel_failed job_id=%s printer_id=%s native_job_id=%s", job.ID, job.PrinterID, job.NativeJobID)
				return &NativeCancelError{Err: err}
			}
			log.Printf("event=native_cancel_completed job_id=%s printer_id=%s native_job_id=%s", job.ID, job.PrinterID, job.NativeJobID)
		}
		changed, err = m.store.UpdateJobStatusIfCurrent(job.ID, "cancelling", "cancelled", "")
		if err != nil {
			return err
		}
		if !changed {
			return errors.New("print job cancellation state changed unexpectedly")
		}
		if job.FilePath != "" {
			m.cleanup(job.FilePath)
		}
		log.Printf("event=job_cancelled job_id=%s printer_id=%s", job.ID, job.PrinterID)
		return nil
	}
	return errors.New("print job changed while cancellation was requested")
}

func isActiveStatus(status string) bool {
	switch status {
	case "held", "queued", "printing", "stopped":
		return true
	default:
		return false
	}
}

func isCancellationStatus(status string) bool {
	return status == "cancelling" || status == "cancelled"
}
