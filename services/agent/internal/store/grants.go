package store

import (
	"database/sql"
	"errors"
	"time"

	"relayprint/services/agent/internal/identity"
)

func (s *Store) EnsurePrinterGrant(printerID, deviceID string) (string, error) {
	var hostDeviceID string
	var shared bool
	if err := s.db.QueryRow(`SELECT host_device_id, shared FROM printers WHERE id = ? AND source = 'local'`, printerID).Scan(&hostDeviceID, &shared); err != nil {
		return "", err
	}
	if !shared {
		return "", errors.New("printer is not shared")
	}
	if deviceID != hostDeviceID {
		var access string
		if err := s.db.QueryRow(`SELECT access FROM devices WHERE id = ?`, deviceID).Scan(&access); err != nil {
			return "", err
		}
		if access != "allowed" {
			return "", errors.New("device is not allowed")
		}
	}
	var token string
	err := s.db.QueryRow(`SELECT token FROM printer_grants WHERE printer_id = ? AND device_id = ? AND revoked = 0`, printerID, deviceID).Scan(&token)
	if err == nil {
		return s.openSecret(token)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	token, err = identity.Token()
	if err != nil {
		return "", err
	}
	sealed, err := s.sealSecret(token)
	if err != nil {
		return "", err
	}
	_, err = s.db.Exec(`INSERT INTO printer_grants(printer_id, device_id, token, revoked, created_at) VALUES(?, ?, ?, 0, ?) ON CONFLICT(printer_id, device_id) DO UPDATE SET token = excluded.token, revoked = 0, created_at = excluded.created_at`, printerID, deviceID, sealed, time.Now().UTC().Format(time.RFC3339))
	return token, err
}

func (s *Store) ValidatePrinterGrant(printerID, token string) (string, error) {
	rows, err := s.db.Query(`
SELECT g.device_id, g.token
FROM printer_grants g
JOIN printers p ON p.id = g.printer_id
LEFT JOIN devices d ON d.id = g.device_id
WHERE g.printer_id = ? AND g.revoked = 0
  AND p.source = 'local' AND p.shared = 1
  AND (g.device_id = p.host_device_id OR d.access = 'allowed')`, printerID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var deviceID, stored string
		if err := rows.Scan(&deviceID, &stored); err != nil {
			return "", err
		}
		plain, err := s.openSecret(stored)
		if err != nil {
			return "", err
		}
		if secureEqual(plain, token) {
			return deviceID, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return "", sql.ErrNoRows
}

// EnsureDeviceCatalogToken returns the durable capability used by one paired
// device to refresh its shared-printer catalog without repeating pairing.
func (s *Store) EnsureDeviceCatalogToken(deviceID string) (string, error) {
	var access, token string
	if err := s.db.QueryRow(`SELECT access, catalog_token FROM devices WHERE id = ?`, deviceID).Scan(&access, &token); err != nil {
		return "", err
	}
	if access != "allowed" {
		return "", errors.New("device is not allowed")
	}
	if token != "" {
		return s.openSecret(token)
	}
	generated, err := identity.Token()
	if err != nil {
		return "", err
	}
	sealed, err := s.sealSecret(generated)
	if err != nil {
		return "", err
	}
	result, err := s.db.Exec(`UPDATE devices SET catalog_token = ? WHERE id = ? AND access = 'allowed' AND catalog_token = ''`, sealed, deviceID)
	if err != nil {
		return "", err
	}
	if count, _ := result.RowsAffected(); count > 0 {
		return generated, nil
	}
	if err := s.db.QueryRow(`SELECT catalog_token FROM devices WHERE id = ? AND access = 'allowed'`, deviceID).Scan(&token); err != nil {
		return "", err
	}
	if token == "" {
		return "", errors.New("catalog token was not created")
	}
	return s.openSecret(token)
}

// AuthorizeDeviceCatalog accepts the durable catalog capability. For upgrades
// from older versions, an active per-printer capability can bootstrap it once.
func (s *Store) AuthorizeDeviceCatalog(deviceID, token string) (string, bool, error) {
	if token == "" {
		return "", false, errors.New("missing catalog capability")
	}
	var access, catalogToken string
	if err := s.db.QueryRow(`SELECT access, catalog_token FROM devices WHERE id = ?`, deviceID).Scan(&access, &catalogToken); err != nil {
		return "", false, err
	}
	if access != "allowed" {
		return "", false, errors.New("device is not allowed")
	}
	plainCatalogToken, err := s.openSecret(catalogToken)
	if err != nil {
		return "", false, err
	}
	if plainCatalogToken != "" && secureEqual(plainCatalogToken, token) {
		return plainCatalogToken, false, nil
	}
	rows, err := s.db.Query(`SELECT token FROM printer_grants WHERE device_id = ? AND revoked = 0`, deviceID)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	activeGrant := false
	for rows.Next() {
		var stored string
		if err := rows.Scan(&stored); err != nil {
			return "", false, err
		}
		plain, err := s.openSecret(stored)
		if err != nil {
			return "", false, err
		}
		activeGrant = activeGrant || secureEqual(plain, token)
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	if !activeGrant {
		return "", false, errors.New("invalid catalog capability")
	}
	catalogToken, err = s.EnsureDeviceCatalogToken(deviceID)
	return catalogToken, true, err
}

func (s *Store) GrantSharedPrinters(deviceID string) error {
	rows, err := s.db.Query(`SELECT id FROM printers WHERE source = 'local' AND shared = 1`)
	if err != nil {
		return err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.EnsurePrinterGrant(id, deviceID); err != nil {
			return err
		}
	}
	return nil
}
