package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"relayprint/services/agent/internal/model"
)

func (s *Store) ReplaceLocalPrinters(self model.SelfDevice, printers []model.Printer) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	printerIDs := make([]string, 0, len(printers))
	for _, printer := range printers {
		printerIDs = append(printerIDs, printer.ID)
	}
	if len(printerIDs) == 0 {
		if _, err := tx.Exec(`DELETE FROM printers WHERE source = 'local'`); err != nil {
			return err
		}
	} else {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(printerIDs)), ",")
		args := make([]any, 0, len(printerIDs))
		for _, id := range printerIDs {
			args = append(args, id)
		}
		if _, err := tx.Exec(`DELETE FROM printers WHERE source = 'local' AND id NOT IN (`+placeholders+`)`, args...); err != nil {
			return err
		}
	}
	for _, printer := range printers {
		caps, _ := json.Marshal(printer.Capabilities)
		profile, _ := json.Marshal(printer.PrintProfile)
		_, err = tx.Exec(`
INSERT INTO printers(id, system_name, display_name, host_device_id, host_name, owner_name, address, ipp_uri, remote_token, source, status, shared, is_default, capabilities, print_profile, updated_at)
VALUES(?, ?, ?, ?, ?, ?, '', '', '', 'local', ?, 0, 0, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  system_name = excluded.system_name,
  display_name = excluded.display_name,
  host_device_id = excluded.host_device_id,
  host_name = excluded.host_name,
  owner_name = excluded.owner_name,
  status = excluded.status,
  capabilities = excluded.capabilities,
	print_profile = excluded.print_profile,
  updated_at = excluded.updated_at`,
			printer.ID, printer.SystemName, printer.DisplayName, self.ID, self.Hostname, self.OwnerName,
			printer.Status, string(caps), string(profile), now)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) UpsertRemotePrinters(device model.Device, printers []model.Printer) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.Exec(`UPDATE printers SET status = 'offline', shared = 0, updated_at = ? WHERE source = 'remote' AND host_device_id = ?`, now, device.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM printers WHERE source = 'remote' AND host_device_id = ? AND shared = 0 AND system_name = ''`, device.ID); err != nil {
		return err
	}
	printerIDs := make([]string, 0, len(printers))
	for _, printer := range printers {
		if printer.ID == "" || printer.IPPURI == "" || printer.RemoteToken == "" {
			continue
		}
		printerIDs = append(printerIDs, printer.ID)
		var existingSource, existingHost string
		err := tx.QueryRow(`SELECT source, host_device_id FROM printers WHERE id = ?`, printer.ID).Scan(&existingSource, &existingHost)
		if err == nil && (existingSource != "remote" || existingHost != device.ID) {
			return ErrPrinterIdentityConflict
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		caps, _ := json.Marshal(printer.Capabilities)
		profile, _ := json.Marshal(printer.PrintProfile)
		remoteToken, err := s.sealSecret(printer.RemoteToken)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`
INSERT INTO printers(id, system_name, display_name, host_device_id, host_name, owner_name, address, ipp_uri, remote_token, source, status, shared, is_default, capabilities, print_profile, updated_at)
VALUES(?, '', ?, ?, ?, ?, ?, ?, ?, 'remote', ?, 1, 0, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  display_name = excluded.display_name,
  host_name = excluded.host_name,
  owner_name = excluded.owner_name,
  address = excluded.address,
  ipp_uri = excluded.ipp_uri,
  remote_token = excluded.remote_token,
  status = excluded.status,
  shared = 1,
  capabilities = excluded.capabilities,
	print_profile = excluded.print_profile,
  updated_at = excluded.updated_at
WHERE printers.source = 'remote' AND printers.host_device_id = excluded.host_device_id`,
			printer.ID, printer.DisplayName, device.ID, device.Hostname, device.OwnerName, device.Address, printer.IPPURI, remoteToken,
			printer.Status, string(caps), string(profile), now)
		if err != nil {
			return err
		}
	}
	ids, _ := json.Marshal(printerIDs)
	result, err := tx.Exec(`UPDATE devices SET printer_ids = ?, last_seen = ? WHERE id = ? AND access = 'allowed'`, string(ids), now, device.ID)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return ErrDeviceNotAllowed
	}
	return tx.Commit()
}

func (s *Store) SetPrinterShared(id string, shared bool) error {
	result, err := s.db.Exec(`UPDATE printers SET shared = ?, updated_at = ? WHERE id = ? AND source = 'local'`, shared, time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("local printer not found")
	}
	if shared {
		var hostDeviceID string
		if err := s.db.QueryRow(`SELECT host_device_id FROM printers WHERE id = ?`, id).Scan(&hostDeviceID); err != nil {
			return err
		}
		if _, err := s.EnsurePrinterGrant(id, hostDeviceID); err != nil {
			return err
		}
		rows, err := s.db.Query(`SELECT id FROM devices WHERE access = 'allowed'`)
		if err != nil {
			return err
		}
		deviceIDs := []string{}
		for rows.Next() {
			var deviceID string
			if err := rows.Scan(&deviceID); err != nil {
				rows.Close()
				return err
			}
			deviceIDs = append(deviceIDs, deviceID)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, deviceID := range deviceIDs {
			if _, err := s.EnsurePrinterGrant(id, deviceID); err != nil {
				return err
			}
		}
	} else {
		_, err = s.db.Exec(`UPDATE printer_grants SET revoked = 1 WHERE printer_id = ?`, id)
		return err
	}
	return nil
}

func (s *Store) SetPrinterSystemName(id, systemName string) error {
	result, err := s.db.Exec(`UPDATE printers SET system_name = ?, updated_at = ? WHERE id = ? AND source = 'remote'`, systemName, time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		return errors.New("remote printer not found")
	}
	return nil
}

func (s *Store) Printer(id string) (model.Printer, error) {
	var p model.Printer
	var caps string
	var legacyDefault bool
	var profile string
	err := s.db.QueryRow(`SELECT id, system_name, display_name, host_device_id, host_name, owner_name, address, ipp_uri, remote_token, source, status, shared, is_default, capabilities, print_profile, updated_at FROM printers WHERE id = ?`, id).Scan(
		&p.ID, &p.SystemName, &p.DisplayName, &p.HostDeviceID, &p.HostName, &p.OwnerName, &p.Address, &p.IPPURI, &p.RemoteToken, &p.Source, &p.Status, &p.Shared, &legacyDefault, &caps, &profile, &p.UpdatedAt,
	)
	if err == nil {
		p.RemoteToken, err = s.openSecret(p.RemoteToken)
	}
	if err == nil {
		_ = json.Unmarshal([]byte(caps), &p.Capabilities)
		_ = json.Unmarshal([]byte(profile), &p.PrintProfile)
		if p.Capabilities == nil {
			p.Capabilities = []string{}
		}
		p.CanInstall = p.IPPURI != "" && p.RemoteToken != ""
	}
	return p, err
}

func StablePrinterID(deviceID, systemName string) string {
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, systemName)
	parts := strings.Split(deviceID, "_")
	prefix := parts[len(parts)-1]
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}
	return "printer_" + prefix + "_" + strings.Trim(clean, "_")
}

func SortPrinters(items []model.Printer) {
	sort.Slice(items, func(i, j int) bool { return items[i].DisplayName < items[j].DisplayName })
}
