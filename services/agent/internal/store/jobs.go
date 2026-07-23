package store

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
)

func (s *Store) CreateJob(job model.Job) error {
	return s.createJob(job, 0, "", false)
}

func (s *Store) CreateJobLimited(job model.Job, maxActive int) error {
	return s.createJob(job, maxActive, "", false)
}

func (s *Store) CreateJobLimitedAuthorized(job model.Job, maxActive int, token string) error {
	return s.createJob(job, maxActive, token, true)
}

func (s *Store) createJob(job model.Job, maxActive int, token string, authorized bool) error {
	if job.ID == "" {
		id, err := identity.RandomID("job")
		if err != nil {
			return err
		}
		job.ID = id
	}
	if job.Copies < 1 {
		job.Copies = 1
	}
	now := time.Now().UTC().Format(time.RFC3339)
	job.SubmittedAt = now
	job.UpdatedAt = now
	if job.Status == "" {
		job.Status = "queued"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if authorized {
		if err := s.validatePrinterGrantTx(tx, job.PrinterID, job.OwnerDeviceID, token); err != nil {
			return err
		}
	}
	if maxActive > 0 {
		var active int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE printer_id = ? AND owner_device_id = ? AND status IN ('held', 'queued', 'printing', 'stopped', 'cancelling')`, job.PrinterID, job.OwnerDeviceID).Scan(&active); err != nil {
			return err
		}
		if active >= maxActive {
			return ErrActiveJobLimit
		}
	}
	var position int
	_ = tx.QueryRow(`SELECT COUNT(*) + 1 FROM jobs WHERE printer_id = ? AND status IN ('held', 'queued', 'printing', 'stopped', 'cancelling')`, job.PrinterID).Scan(&position)
	job.Position = position
	printTicket, err := json.Marshal(job.PrintTicket)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO jobs(id, printer_id, printer_name, owner_device_id, owner_name, document_name, file_path, native_job_id, status, position, pages, copies, print_ticket, submitted_at, updated_at, error) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
		job.ID, job.PrinterID, job.PrinterName, job.OwnerDeviceID, job.OwnerName, job.DocumentName, job.FilePath,
		job.NativeJobID, job.Status, job.Position, job.Pages, job.Copies, string(printTicket), job.SubmittedAt, job.UpdatedAt)
	if err != nil {
		return err
	}
	if err := recomputePositions(tx, job.PrinterID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateJobStatus(id, status, errorMessage string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var printerID string
	if err := tx.QueryRow(`SELECT printer_id FROM jobs WHERE id = ?`, id).Scan(&printerID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE id = ?`, status, errorMessage, time.Now().UTC().Format(time.RFC3339), id); err != nil {
		return err
	}
	if err := recomputePositions(tx, printerID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateJobStatusIfCurrent(id, currentStatus, status, errorMessage string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var printerID string
	if err := tx.QueryRow(`SELECT printer_id FROM jobs WHERE id = ?`, id).Scan(&printerID); err != nil {
		return false, err
	}
	result, err := tx.Exec(`UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE id = ? AND status = ?`, status, errorMessage, time.Now().UTC().Format(time.RFC3339), id, currentStatus)
	if err != nil {
		return false, err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return false, tx.Commit()
	}
	if err := recomputePositions(tx, printerID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Store) SetNativeJob(id, nativeJobID, status string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var printerID string
	if err := tx.QueryRow(`SELECT printer_id FROM jobs WHERE id = ?`, id).Scan(&printerID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE jobs SET native_job_id = ?, status = ?, updated_at = ? WHERE id = ?`, nativeJobID, status, time.Now().UTC().Format(time.RFC3339), id); err != nil {
		return err
	}
	if err := recomputePositions(tx, printerID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetNativeJobIfCurrent(id, currentStatus, nativeJobID, status string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var printerID string
	if err := tx.QueryRow(`SELECT printer_id FROM jobs WHERE id = ?`, id).Scan(&printerID); err != nil {
		return false, err
	}
	result, err := tx.Exec(`UPDATE jobs SET native_job_id = ?, status = ?, error = '', updated_at = ? WHERE id = ? AND status = ?`, nativeJobID, status, time.Now().UTC().Format(time.RFC3339), id, currentStatus)
	if err != nil {
		return false, err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return false, tx.Commit()
	}
	if err := recomputePositions(tx, printerID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Store) CreateIPPJob(relayJobID, printerID string) (int, error) {
	result, err := s.db.Exec(`INSERT INTO ipp_jobs(relay_job_id, printer_id, created_at) VALUES(?, ?, ?)`, relayJobID, printerID, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	return int(id), err
}

func (s *Store) JobByIPPID(jobID int) (model.Job, error) {
	var job model.Job
	var printTicket string
	err := s.db.QueryRow(`
SELECT j.id, j.printer_id, j.printer_name, j.owner_device_id, j.owner_name, j.document_name, j.file_path, j.native_job_id, j.status, j.position, j.pages, j.copies, j.print_ticket, j.submitted_at, j.updated_at, j.error
FROM jobs j JOIN ipp_jobs i ON i.relay_job_id = j.id WHERE i.job_id = ?`, jobID).Scan(
		&job.ID, &job.PrinterID, &job.PrinterName, &job.OwnerDeviceID, &job.OwnerName, &job.DocumentName, &job.FilePath, &job.NativeJobID, &job.Status, &job.Position, &job.Pages, &job.Copies, &printTicket, &job.SubmittedAt, &job.UpdatedAt, &job.Error,
	)
	if err == nil {
		_ = json.Unmarshal([]byte(printTicket), &job.PrintTicket)
	}
	return job, err
}

func (s *Store) AttachJobDocument(id, filePath string) error {
	result, err := s.db.Exec(`UPDATE jobs SET file_path = ?, status = 'queued', updated_at = ? WHERE id = ? AND file_path = '' AND status = 'held'`, filePath, time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("job does not accept another document")
	}
	return nil
}

func (s *Store) AttachJobDocumentAuthorized(id, filePath, printerID, deviceID, token string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.validatePrinterGrantTx(tx, printerID, deviceID, token); err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE jobs SET file_path = ?, status = 'queued', updated_at = ? WHERE id = ? AND printer_id = ? AND owner_device_id = ? AND file_path = '' AND status = 'held'`, filePath, time.Now().UTC().Format(time.RFC3339), id, printerID, deviceID)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("job does not accept another document")
	}
	return tx.Commit()
}

func (s *Store) validatePrinterGrantTx(tx *sql.Tx, printerID, deviceID, token string) error {
	var stored string
	err := tx.QueryRow(`
SELECT g.token
FROM printer_grants g
JOIN printers p ON p.id = g.printer_id
LEFT JOIN devices d ON d.id = g.device_id
WHERE g.printer_id = ? AND g.device_id = ? AND g.revoked = 0
  AND p.source = 'local' AND p.shared = 1
  AND (g.device_id = p.host_device_id OR d.access = 'allowed')`, printerID, deviceID).Scan(&stored)
	if err != nil {
		return ErrPrinterGrantInvalid
	}
	plain, err := s.openSecret(stored)
	if err != nil || !secureEqual(plain, token) {
		return ErrPrinterGrantInvalid
	}
	return nil
}

func secureEqual(left, right string) bool {
	return len(left) == len(right) && subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func (s *Store) IPPJobID(relayJobID string) (int, error) {
	var jobID int
	err := s.db.QueryRow(`SELECT job_id FROM ipp_jobs WHERE relay_job_id = ?`, relayJobID).Scan(&jobID)
	return jobID, err
}

func (s *Store) CancelJob(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var printerID string
	if err := tx.QueryRow(`SELECT printer_id FROM jobs WHERE id = ?`, id).Scan(&printerID); err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE jobs SET status = 'cancelled', error = '', position = 0, updated_at = ? WHERE id = ? AND status IN ('held', 'queued', 'printing', 'stopped', 'cancelling')`, time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("active job not found")
	}
	if err := recomputePositions(tx, printerID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CancelJobs(printerID, ownerDeviceID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE jobs SET status = 'cancelled', error = '', position = 0, updated_at = ? WHERE printer_id = ? AND owner_device_id = ? AND status IN ('held', 'queued', 'printing', 'stopped', 'cancelling')`, time.Now().UTC().Format(time.RFC3339), printerID, ownerDeviceID); err != nil {
		return err
	}
	if err := recomputePositions(tx, printerID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Job(id string) (model.Job, error) {
	var job model.Job
	var printTicket string
	err := s.db.QueryRow(`SELECT id, printer_id, printer_name, owner_device_id, owner_name, document_name, file_path, native_job_id, status, position, pages, copies, print_ticket, submitted_at, updated_at, error FROM jobs WHERE id = ?`, id).Scan(
		&job.ID, &job.PrinterID, &job.PrinterName, &job.OwnerDeviceID, &job.OwnerName, &job.DocumentName, &job.FilePath, &job.NativeJobID, &job.Status, &job.Position, &job.Pages, &job.Copies, &printTicket, &job.SubmittedAt, &job.UpdatedAt, &job.Error,
	)
	if err == nil {
		_ = json.Unmarshal([]byte(printTicket), &job.PrintTicket)
	}
	return job, err
}

func (s *Store) JobsForDevice(printerID, ownerDeviceID string) ([]model.Job, error) {
	rows, err := s.db.Query(`SELECT id, printer_id, printer_name, owner_device_id, owner_name, document_name, status, position, pages, copies, submitted_at, updated_at, error FROM jobs WHERE printer_id = ? AND owner_device_id = ? ORDER BY submitted_at DESC LIMIT 100`, printerID, ownerDeviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []model.Job{}
	for rows.Next() {
		var job model.Job
		if err := rows.Scan(&job.ID, &job.PrinterID, &job.PrinterName, &job.OwnerDeviceID, &job.OwnerName, &job.DocumentName, &job.Status, &job.Position, &job.Pages, &job.Copies, &job.SubmittedAt, &job.UpdatedAt, &job.Error); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Store) ActiveJobCount(printerID, ownerDeviceID string) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE printer_id = ? AND owner_device_id = ? AND status IN ('held', 'queued', 'printing', 'stopped', 'cancelling')`, printerID, ownerDeviceID).Scan(&count)
	return count, err
}

func recomputePositions(tx *sql.Tx, printerID string) error {
	rows, err := tx.Query(`SELECT id FROM jobs WHERE printer_id = ? AND status IN ('held', 'queued', 'printing', 'stopped', 'cancelling') ORDER BY submitted_at, id`, printerID)
	if err != nil {
		return err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE jobs SET position = 0 WHERE printer_id = ? AND status NOT IN ('held', 'queued', 'printing', 'stopped', 'cancelling')`, printerID); err != nil {
		return err
	}
	for index, id := range ids {
		if _, err := tx.Exec(`UPDATE jobs SET position = ? WHERE id = ?`, index+1, id); err != nil {
			return err
		}
	}
	return nil
}
