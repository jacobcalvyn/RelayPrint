package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"relayprint/services/agent/internal/model"
)

func (s *Store) UpsertDevice(device model.Device) error {
	if device.Access == "" || device.Access == "pending" {
		device.Access = "discovered"
	}
	if device.Access != "discovered" && device.Access != "allowed" && device.Access != "blocked" {
		return errors.New("invalid device access")
	}
	ids, _ := json.Marshal(device.PrinterIDs)
	catalogToken, err := s.sealSecret(device.CatalogToken)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
	INSERT INTO devices(id, owner_name, hostname, ip, address, fingerprint, public_key, catalog_token, status, access, printer_ids, last_seen)
	VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
	  owner_name = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.owner_name ELSE excluded.owner_name END,
	  hostname = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.hostname ELSE excluded.hostname END,
	  ip = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.ip ELSE excluded.ip END,
	  address = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.address ELSE excluded.address END,
	  fingerprint = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.fingerprint ELSE excluded.fingerprint END,
	  public_key = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.public_key ELSE excluded.public_key END,
	  catalog_token = CASE WHEN excluded.catalog_token <> '' THEN excluded.catalog_token ELSE devices.catalog_token END,
	  status = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.status ELSE excluded.status END,
	  printer_ids = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.printer_ids ELSE excluded.printer_ids END,
	  last_seen = CASE WHEN devices.access IN ('allowed', 'blocked') AND excluded.access = 'discovered' THEN devices.last_seen ELSE excluded.last_seen END`,
		device.ID, device.OwnerName, device.Hostname, device.IP, device.Address, device.Fingerprint, device.PublicKey, catalogToken,
		device.Status, device.Access, string(ids), device.LastSeen)
	return err
}

func (s *Store) Device(id string) (model.Device, error) {
	var device model.Device
	var printerIDs string
	err := s.db.QueryRow(`SELECT id, owner_name, hostname, ip, address, fingerprint, public_key, catalog_token, status, access, printer_ids, last_seen FROM devices WHERE id = ?`, id).Scan(
		&device.ID, &device.OwnerName, &device.Hostname, &device.IP, &device.Address, &device.Fingerprint,
		&device.PublicKey, &device.CatalogToken, &device.Status, &device.Access, &printerIDs, &device.LastSeen,
	)
	if err == nil {
		device.CatalogToken, err = s.openSecret(device.CatalogToken)
	}
	if err == nil {
		_ = json.Unmarshal([]byte(printerIDs), &device.PrinterIDs)
	}
	return device, err
}

func (s *Store) MarkDeviceReconnectRequired(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE devices SET status = 'reconnect_required' WHERE id = ? AND access = 'allowed'`, id)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("paired device not found")
	}
	if _, err := tx.Exec(`UPDATE printers SET status = 'offline', updated_at = ? WHERE source = 'remote' AND host_device_id = ?`, time.Now().UTC().Format(time.RFC3339), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetDeviceAccess(id, access string) error {
	if access != "allowed" && access != "blocked" {
		return errors.New("invalid device access")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current string
	if err := tx.QueryRow(`SELECT access FROM devices WHERE id = ?`, id).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("device not found")
		}
		return err
	}
	if current == "discovered" {
		return errors.New("device must complete pairing before printer access can change")
	}
	if access == "allowed" && current != "blocked" {
		return errors.New("only a blocked paired device can be restored")
	}
	if access == "blocked" && current != "allowed" {
		return errors.New("only an allowed paired device can be blocked")
	}
	result, err := tx.Exec(`UPDATE devices SET access = ? WHERE id = ?`, access, id)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("device not found")
	}
	if access == "blocked" {
		if _, err = tx.Exec(`UPDATE printer_grants SET revoked = 1 WHERE device_id = ?`, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if access == "allowed" {
		return s.GrantSharedPrinters(id)
	}
	return nil
}

// CompleteDevicePairing is the only transition from discovery to authorized
// printer access. Callers must validate the pairing code before invoking it.
func (s *Store) CompleteDevicePairing(id string) error {
	result, err := s.db.Exec(`UPDATE devices SET access = 'allowed' WHERE id = ?`, id)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("device not found")
	}
	return s.GrantSharedPrinters(id)
}

func (s *Store) InstalledRemoteQueuesForDevice(id string) ([]string, error) {
	rows, err := s.db.Query(`SELECT system_name FROM printers WHERE source = 'remote' AND host_device_id = ? AND system_name <> '' ORDER BY system_name`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	queues := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		queues = append(queues, name)
	}
	return queues, rows.Err()
}

// ForgetDevice removes local trust and metadata. The other computer keeps its
// own relationship until the user forgets this computer there as well.
func (s *Store) ForgetDevice(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`DELETE FROM devices WHERE id = ?`, id)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("device not found")
	}
	if _, err := tx.Exec(`UPDATE printer_grants SET revoked = 1 WHERE device_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM jobs WHERE printer_id IN (SELECT id FROM printers WHERE source = 'remote' AND host_device_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM printers WHERE source = 'remote' AND host_device_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// PruneStaleDiscovered removes discovery-only identities that have not been
// seen recently. Paired and blocked devices are retained for explicit user
// control and auditability.
func (s *Store) PruneStaleDiscovered(now time.Time) (int64, error) {
	cutoff := now.UTC().Add(-staleDiscoveredRetention).Format(time.RFC3339)
	result, err := s.db.Exec(`DELETE FROM devices WHERE access = 'discovered' AND (last_seen = '' OR last_seen < ?)`, cutoff)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
