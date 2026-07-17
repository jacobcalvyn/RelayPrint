package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/secretstore"
)

type Store struct {
	db        *sql.DB
	secretKey []byte
}

var (
	ErrActiveJobLimit          = errors.New("active job limit reached")
	ErrInvalidPairingPIN       = errors.New("invalid or expired pairing code")
	ErrPairingRateLimited      = errors.New("pairing attempts are temporarily rate limited")
	ErrPrinterIdentityConflict = errors.New("printer identity belongs to another host")
	ErrPrinterGrantInvalid     = errors.New("invalid or revoked printer grant")
)

const (
	secretPrefix             = "enc:v1:"
	currentLANProtocol       = "3"
	deviceOnlineTTL          = 3 * time.Minute
	staleDiscoveredRetention = 24 * time.Hour
	pairingAttemptWindow     = 10 * time.Minute
	pairingBlockDuration     = 10 * time.Minute
	pairingSourceLimit       = 5
	pairingGlobalLimit       = 25
)

func Open(path string) (*Store, error) {
	dataDir := filepath.Dir(path)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	secretKey, err := secretstore.MasterKey(dataDir)
	if err != nil {
		return nil, fmt.Errorf("open operating-system secret store: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, secretKey: secretKey}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.migrateSecrets(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.migrateLANProtocol(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS printers (
  id TEXT PRIMARY KEY,
  system_name TEXT NOT NULL,
  display_name TEXT NOT NULL,
  host_device_id TEXT NOT NULL,
  host_name TEXT NOT NULL,
  owner_name TEXT NOT NULL,
  address TEXT NOT NULL DEFAULT '',
  ipp_uri TEXT NOT NULL DEFAULT '',
  remote_token TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL,
  status TEXT NOT NULL,
  shared INTEGER NOT NULL DEFAULT 0,
  is_default INTEGER NOT NULL DEFAULT 0,
  capabilities TEXT NOT NULL DEFAULT '[]',
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS devices (
  id TEXT PRIMARY KEY,
  owner_name TEXT NOT NULL,
  hostname TEXT NOT NULL,
  ip TEXT NOT NULL DEFAULT '',
	  address TEXT NOT NULL DEFAULT '',
	  fingerprint TEXT NOT NULL DEFAULT '',
	  public_key TEXT NOT NULL DEFAULT '',
	  catalog_token TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  access TEXT NOT NULL DEFAULT 'discovered',
  printer_ids TEXT NOT NULL DEFAULT '[]',
  last_seen TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS jobs (
  id TEXT PRIMARY KEY,
  printer_id TEXT NOT NULL,
  printer_name TEXT NOT NULL,
  owner_device_id TEXT NOT NULL,
  owner_name TEXT NOT NULL,
  document_name TEXT NOT NULL,
  file_path TEXT NOT NULL DEFAULT '',
  native_job_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  position INTEGER NOT NULL,
  pages INTEGER NOT NULL DEFAULT 0,
  copies INTEGER NOT NULL DEFAULT 1,
  submitted_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS ipp_jobs (
  job_id INTEGER PRIMARY KEY AUTOINCREMENT,
  relay_job_id TEXT NOT NULL UNIQUE,
  printer_id TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS printer_grants (
  printer_id TEXT NOT NULL,
  device_id TEXT NOT NULL,
  token TEXT NOT NULL UNIQUE,
  revoked INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  PRIMARY KEY(printer_id, device_id)
);
CREATE TABLE IF NOT EXISTS pairing_rate_limits (
  scope TEXT PRIMARY KEY,
  window_start INTEGER NOT NULL,
  failures INTEGER NOT NULL,
  blocked_until INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_jobs_printer_status ON jobs(printer_id, status, submitted_at);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Existing development databases predate the remote IPP URI column.
	if _, err := s.db.Exec(`ALTER TABLE printers ADD COLUMN ipp_uri TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return err
	}
	if _, err := s.db.Exec(`ALTER TABLE printers ADD COLUMN remote_token TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return err
	}
	if _, err := s.db.Exec(`ALTER TABLE jobs ADD COLUMN native_job_id TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return err
	}
	if _, err := s.db.Exec(`ALTER TABLE devices ADD COLUMN catalog_token TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return err
	}
	if _, err := s.db.Exec(`ALTER TABLE devices ADD COLUMN public_key TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return err
	}
	// Discovery is not an incoming pairing request. Versions before 0.1.6
	// stored both concepts as "pending", which made the UI offer false approval.
	if _, err := s.db.Exec(`UPDATE devices SET access = 'discovered' WHERE access = 'pending'`); err != nil {
		return err
	}
	// Older builds could leave a live capability behind when a paired device
	// was blocked. Reconcile that inconsistent state before serving requests.
	if _, err := s.db.Exec(`UPDATE printer_grants SET revoked = 1 WHERE revoked = 0 AND device_id IN (SELECT id FROM devices WHERE access = 'blocked')`); err != nil {
		return err
	}
	// LAN protocol versions before TLS could leave plaintext endpoints in a
	// current-version development database. Never retain those endpoints as a
	// pairing or capability target; discovery will repopulate a verified HTTPS
	// address when the peer is seen again.
	if _, err := s.db.Exec(`UPDATE devices SET address = '' WHERE address <> '' AND (address <> TRIM(address) OR SUBSTR(address, 1, 8) <> 'https://')`); err != nil {
		return err
	}
	return nil
}

func (s *Store) sealSecret(value string) (string, error) {
	if value == "" {
		return value, nil
	}
	block, err := aes.NewCipher(s.secretKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(value), nil)
	return secretPrefix + base64.RawStdEncoding.EncodeToString(sealed), nil
}

func (s *Store) openSecret(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !strings.HasPrefix(value, secretPrefix) {
		return value, nil
	}
	encoded := strings.TrimPrefix(value, secretPrefix)
	sealed, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return "", errors.New("stored secret is corrupted")
	}
	block, err := aes.NewCipher(s.secretKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(sealed) < gcm.NonceSize() {
		return "", errors.New("stored secret is truncated")
	}
	plain, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
	if err != nil {
		return "", errors.New("stored secret could not be decrypted")
	}
	return string(plain), nil
}

// normalizeStoredSecret preserves valid envelopes and seals every other value
// as opaque plaintext. In particular, an external token that happens to start
// with secretPrefix must never be trusted as an internal encrypted envelope.
func (s *Store) normalizeStoredSecret(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if strings.HasPrefix(value, secretPrefix) {
		if _, err := s.openSecret(value); err == nil {
			return value, nil
		}
	}
	return s.sealSecret(value)
}

func (s *Store) migrateSecrets() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	type target struct {
		table string
		key   string
		key2  string
		value string
	}
	targets := []target{}
	var privateKey string
	if err := tx.QueryRow(`SELECT value FROM settings WHERE key = 'identity_private'`).Scan(&privateKey); err == nil {
		targets = append(targets, target{table: "settings", key: "identity_private", value: privateKey})
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := tx.Query(`SELECT id, catalog_token FROM devices WHERE catalog_token <> ''`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, value string
		if err := rows.Scan(&id, &value); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, target{table: "devices", key: id, value: value})
	}
	if err := rows.Close(); err != nil {
		return err
	}
	rows, err = tx.Query(`SELECT printer_id, device_id, token FROM printer_grants WHERE token <> ''`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var printerID, deviceID, value string
		if err := rows.Scan(&printerID, &deviceID, &value); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, target{table: "printer_grants", key: printerID, key2: deviceID, value: value})
	}
	if err := rows.Close(); err != nil {
		return err
	}
	rows, err = tx.Query(`SELECT id, remote_token FROM printers WHERE remote_token <> ''`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, value string
		if err := rows.Scan(&id, &value); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, target{table: "printers", key: id, value: value})
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range targets {
		sealed, err := s.normalizeStoredSecret(item.value)
		if err != nil {
			return err
		}
		if sealed == item.value {
			continue
		}
		switch item.table {
		case "settings":
			_, err = tx.Exec(`UPDATE settings SET value = ? WHERE key = ?`, sealed, item.key)
		case "devices":
			_, err = tx.Exec(`UPDATE devices SET catalog_token = ? WHERE id = ?`, sealed, item.key)
		case "printer_grants":
			_, err = tx.Exec(`UPDATE printer_grants SET token = ? WHERE printer_id = ? AND device_id = ?`, sealed, item.key, item.key2)
		case "printers":
			_, err = tx.Exec(`UPDATE printers SET remote_token = ? WHERE id = ?`, sealed, item.key)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) migrateLANProtocol() error {
	var version string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = 'lan_protocol_version'`).Scan(&version)
	if err == nil && version == currentLANProtocol {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var paired int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM devices WHERE access IN ('allowed', 'blocked')`).Scan(&paired); err != nil {
		return err
	}
	if paired > 0 {
		if _, err := tx.Exec(`UPDATE devices SET access = 'discovered', address = '', catalog_token = '', printer_ids = '[]' WHERE access IN ('allowed', 'blocked')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE printer_grants SET revoked = 1`); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE printers SET status = 'offline', shared = 0, ipp_uri = '', remote_token = '' WHERE source = 'remote'`); err != nil {
			return err
		}
		pin, err := identity.PairingPIN()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE settings SET value = ? WHERE key = 'pairing_pin'`, pin); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO settings(key, value) VALUES('lan_protocol_version', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, currentLANProtocol); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) EnsureSelf(ownerName, hostname string) (model.SelfDevice, error) {
	deviceID, err := s.setting("device_id")
	if errors.Is(err, sql.ErrNoRows) {
		deviceID, err = identity.RandomID("dev")
		if err == nil {
			err = s.setSetting("device_id", deviceID)
		}
	}
	if err != nil {
		return model.SelfDevice{}, err
	}
	publicKey, err := s.setting("identity_public")
	if errors.Is(err, sql.ErrNoRows) {
		var privateKey string
		publicKey, privateKey, err = identity.GenerateKeyPair()
		if err == nil {
			err = s.setSetting("identity_public", publicKey)
		}
		if err == nil {
			err = s.setSecretSetting("identity_private", privateKey)
		}
	}
	if err != nil {
		return model.SelfDevice{}, err
	}

	storedOwner, err := s.setting("owner_name")
	if errors.Is(err, sql.ErrNoRows) || strings.TrimSpace(storedOwner) == "" {
		storedOwner = ownerName
		err = s.setSetting("owner_name", storedOwner)
	}
	if err != nil {
		return model.SelfDevice{}, err
	}

	pin, err := s.setting("pairing_pin")
	if errors.Is(err, sql.ErrNoRows) {
		pin, err = identity.PairingPIN()
		if err == nil {
			err = s.setSetting("pairing_pin", pin)
		}
	}
	if err != nil {
		return model.SelfDevice{}, err
	}

	return model.SelfDevice{
		ID:          deviceID,
		OwnerName:   storedOwner,
		Hostname:    hostname,
		Fingerprint: identity.Fingerprint(publicKey),
		PublicKey:   publicKey,
		PairingPIN:  pin,
	}, nil
}

func (s *Store) UpdateOwner(owner string) error {
	owner = strings.TrimSpace(owner)
	if owner == "" || len(owner) > 80 {
		return errors.New("owner name must contain 1-80 characters")
	}
	return s.setSetting("owner_name", owner)
}

func (s *Store) RotatePIN() (string, error) {
	pin, err := identity.PairingPIN()
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO settings(key, value) VALUES('pairing_pin', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, pin); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM pairing_rate_limits`); err != nil {
		return "", err
	}
	return pin, tx.Commit()
}

// ConsumePairingPIN verifies and rotates the pairing code in one transaction.
// Failed attempts are durably limited per source and across all sources.
func (s *Store) ConsumePairingPIN(source, provided string, now time.Time) (string, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "unknown"
	}
	now = now.UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	type limitState struct {
		scope        string
		windowStart  int64
		failures     int
		blockedUntil int64
		limit        int
	}
	states := []limitState{
		{scope: "source:" + source, limit: pairingSourceLimit},
		{scope: "global", limit: pairingGlobalLimit},
	}
	rateLimited := false
	for index := range states {
		state := &states[index]
		err := tx.QueryRow(`SELECT window_start, failures, blocked_until FROM pairing_rate_limits WHERE scope = ?`, state.scope).Scan(&state.windowStart, &state.failures, &state.blockedUntil)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if errors.Is(err, sql.ErrNoRows) || now.Unix()-state.windowStart >= int64(pairingAttemptWindow/time.Second) {
			state.windowStart = now.Unix()
			state.failures = 0
			if state.blockedUntil <= now.Unix() {
				state.blockedUntil = 0
			}
		}
		if state.blockedUntil > now.Unix() {
			rateLimited = true
		}
	}

	var expected string
	if err := tx.QueryRow(`SELECT value FROM settings WHERE key = 'pairing_pin'`).Scan(&expected); err != nil {
		return "", err
	}
	provided = strings.ReplaceAll(strings.TrimSpace(provided), "-", "")
	expected = strings.ReplaceAll(expected, "-", "")
	valid := len(provided) == len(expected) && subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
	if rateLimited {
		return "", ErrPairingRateLimited
	}
	if !valid {
		blocked := false
		for index := range states {
			state := &states[index]
			state.failures++
			if state.failures >= state.limit {
				state.blockedUntil = now.Add(pairingBlockDuration).Unix()
				blocked = true
			}
			if _, err := tx.Exec(`INSERT INTO pairing_rate_limits(scope, window_start, failures, blocked_until) VALUES(?, ?, ?, ?) ON CONFLICT(scope) DO UPDATE SET window_start = excluded.window_start, failures = excluded.failures, blocked_until = excluded.blocked_until`, state.scope, state.windowStart, state.failures, state.blockedUntil); err != nil {
				return "", err
			}
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		if blocked {
			return "", ErrPairingRateLimited
		}
		return "", ErrInvalidPairingPIN
	}

	newPIN, err := identity.PairingPIN()
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE settings SET value = ? WHERE key = 'pairing_pin'`, newPIN); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM pairing_rate_limits`); err != nil {
		return "", err
	}
	return newPIN, tx.Commit()
}

func (s *Store) setting(key string) (string, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	return value, err
}

func (s *Store) SignIdentity(message []byte) (string, error) {
	privateKey, err := s.secretSetting("identity_private")
	if err != nil {
		return "", err
	}
	return identity.Sign(privateKey, message)
}

func (s *Store) TLSCertificate(self model.SelfDevice) (tls.Certificate, error) {
	privateKey, err := s.secretSetting("identity_private")
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM, keyPEM, err := identity.Certificate(privateKey, self.ID, self.Hostname)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}

func (s *Store) setSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *Store) secretSetting(key string) (string, error) {
	value, err := s.setting(key)
	if err != nil {
		return "", err
	}
	return s.openSecret(value)
}

func (s *Store) setSecretSetting(key, value string) error {
	sealed, err := s.sealSecret(value)
	if err != nil {
		return err
	}
	return s.setSetting(key, sealed)
}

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
		_, err = tx.Exec(`
INSERT INTO printers(id, system_name, display_name, host_device_id, host_name, owner_name, address, ipp_uri, remote_token, source, status, shared, is_default, capabilities, updated_at)
VALUES(?, ?, ?, ?, ?, ?, '', '', '', 'local', ?, 0, 0, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  system_name = excluded.system_name,
  display_name = excluded.display_name,
  host_device_id = excluded.host_device_id,
  host_name = excluded.host_name,
  owner_name = excluded.owner_name,
  status = excluded.status,
  capabilities = excluded.capabilities,
  updated_at = excluded.updated_at`,
			printer.ID, printer.SystemName, printer.DisplayName, self.ID, self.Hostname, self.OwnerName,
			printer.Status, string(caps), now)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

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
		remoteToken, err := s.sealSecret(printer.RemoteToken)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`
INSERT INTO printers(id, system_name, display_name, host_device_id, host_name, owner_name, address, ipp_uri, remote_token, source, status, shared, is_default, capabilities, updated_at)
VALUES(?, '', ?, ?, ?, ?, ?, ?, ?, 'remote', ?, 1, 0, ?, ?)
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
  updated_at = excluded.updated_at
WHERE printers.source = 'remote' AND printers.host_device_id = excluded.host_device_id`,
			printer.ID, printer.DisplayName, device.ID, device.Hostname, device.OwnerName, device.Address, printer.IPPURI, remoteToken,
			printer.Status, string(caps), now)
		if err != nil {
			return err
		}
	}
	ids, _ := json.Marshal(printerIDs)
	if _, err := tx.Exec(`UPDATE devices SET access = 'allowed', printer_ids = ?, last_seen = ? WHERE id = ?`, string(ids), now, device.ID); err != nil {
		return err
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
	err := s.db.QueryRow(`SELECT id, system_name, display_name, host_device_id, host_name, owner_name, address, ipp_uri, remote_token, source, status, shared, is_default, capabilities, updated_at FROM printers WHERE id = ?`, id).Scan(
		&p.ID, &p.SystemName, &p.DisplayName, &p.HostDeviceID, &p.HostName, &p.OwnerName, &p.Address, &p.IPPURI, &p.RemoteToken, &p.Source, &p.Status, &p.Shared, &legacyDefault, &caps, &p.UpdatedAt,
	)
	if err == nil {
		p.RemoteToken, err = s.openSecret(p.RemoteToken)
	}
	if err == nil {
		_ = json.Unmarshal([]byte(caps), &p.Capabilities)
		if p.Capabilities == nil {
			p.Capabilities = []string{}
		}
		p.CanInstall = p.IPPURI != "" && p.RemoteToken != ""
	}
	return p, err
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
	_, err = tx.Exec(`INSERT INTO jobs(id, printer_id, printer_name, owner_device_id, owner_name, document_name, file_path, native_job_id, status, position, pages, copies, submitted_at, updated_at, error) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
		job.ID, job.PrinterID, job.PrinterName, job.OwnerDeviceID, job.OwnerName, job.DocumentName, job.FilePath,
		job.NativeJobID, job.Status, job.Position, job.Pages, job.Copies, job.SubmittedAt, job.UpdatedAt)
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
	err := s.db.QueryRow(`
SELECT j.id, j.printer_id, j.printer_name, j.owner_device_id, j.owner_name, j.document_name, j.file_path, j.native_job_id, j.status, j.position, j.pages, j.copies, j.submitted_at, j.updated_at, j.error
FROM jobs j JOIN ipp_jobs i ON i.relay_job_id = j.id WHERE i.job_id = ?`, jobID).Scan(
		&job.ID, &job.PrinterID, &job.PrinterName, &job.OwnerDeviceID, &job.OwnerName, &job.DocumentName, &job.FilePath, &job.NativeJobID, &job.Status, &job.Position, &job.Pages, &job.Copies, &job.SubmittedAt, &job.UpdatedAt, &job.Error,
	)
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
	err := s.db.QueryRow(`SELECT id, printer_id, printer_name, owner_device_id, owner_name, document_name, file_path, native_job_id, status, position, pages, copies, submitted_at, updated_at, error FROM jobs WHERE id = ?`, id).Scan(
		&job.ID, &job.PrinterID, &job.PrinterName, &job.OwnerDeviceID, &job.OwnerName, &job.DocumentName, &job.FilePath, &job.NativeJobID, &job.Status, &job.Position, &job.Pages, &job.Copies, &job.SubmittedAt, &job.UpdatedAt, &job.Error,
	)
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

func (s *Store) State(self model.SelfDevice) (model.State, error) {
	printers, err := s.printers()
	if err != nil {
		return model.State{}, err
	}
	devices, err := s.devicesAt(time.Now().UTC())
	if err != nil {
		return model.State{}, err
	}
	jobs, err := s.jobs()
	if err != nil {
		return model.State{}, err
	}
	return model.State{Self: self, Printers: printers, Devices: devices, Jobs: jobs}, nil
}

func (s *Store) printers() ([]model.Printer, error) {
	rows, err := s.db.Query(`SELECT id, system_name, display_name, host_device_id, host_name, owner_name, address, ipp_uri, remote_token, source, status, shared, is_default, capabilities, updated_at FROM printers ORDER BY source, display_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []model.Printer{}
	for rows.Next() {
		var p model.Printer
		var caps string
		var legacyDefault bool
		if err := rows.Scan(&p.ID, &p.SystemName, &p.DisplayName, &p.HostDeviceID, &p.HostName, &p.OwnerName, &p.Address, &p.IPPURI, &p.RemoteToken, &p.Source, &p.Status, &p.Shared, &legacyDefault, &caps, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.RemoteToken, err = s.openSecret(p.RemoteToken)
		if err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(caps), &p.Capabilities)
		if p.Capabilities == nil {
			p.Capabilities = []string{}
		}
		p.CanInstall = p.IPPURI != "" && p.RemoteToken != ""
		items = append(items, p)
	}
	return items, rows.Err()
}

func (s *Store) devices() ([]model.Device, error) {
	return s.devicesAt(time.Now().UTC())
}

func (s *Store) devicesAt(now time.Time) ([]model.Device, error) {
	rows, err := s.db.Query(`SELECT id, owner_name, hostname, ip, address, fingerprint, public_key, catalog_token, status, access, printer_ids, last_seen FROM devices ORDER BY status DESC, owner_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []model.Device{}
	for rows.Next() {
		var d model.Device
		var ids string
		if err := rows.Scan(&d.ID, &d.OwnerName, &d.Hostname, &d.IP, &d.Address, &d.Fingerprint, &d.PublicKey, &d.CatalogToken, &d.Status, &d.Access, &ids, &d.LastSeen); err != nil {
			return nil, err
		}
		d.CatalogToken, err = s.openSecret(d.CatalogToken)
		if err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ids), &d.PrinterIDs)
		if d.PrinterIDs == nil {
			d.PrinterIDs = []string{}
		}
		lastSeen, parseErr := time.Parse(time.RFC3339, d.LastSeen)
		recent := parseErr == nil && now.Sub(lastSeen) <= deviceOnlineTTL
		if !recent {
			d.Status = "offline"
			if d.Access == "discovered" {
				continue
			}
		}
		items = append(items, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Status != items[j].Status {
			return items[i].Status == "online"
		}
		return items[i].OwnerName < items[j].OwnerName
	})
	return items, nil
}

func (s *Store) jobs() ([]model.Job, error) {
	rows, err := s.db.Query(`SELECT id, printer_id, printer_name, owner_device_id, owner_name, document_name, native_job_id, status, position, pages, copies, submitted_at, updated_at, error FROM jobs ORDER BY submitted_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []model.Job{}
	for rows.Next() {
		var j model.Job
		if err := rows.Scan(&j.ID, &j.PrinterID, &j.PrinterName, &j.OwnerDeviceID, &j.OwnerName, &j.DocumentName, &j.NativeJobID, &j.Status, &j.Position, &j.Pages, &j.Copies, &j.SubmittedAt, &j.UpdatedAt, &j.Error); err != nil {
			return nil, err
		}
		items = append(items, j)
	}
	return items, rows.Err()
}

func (s *Store) SeedDemo(self model.SelfDevice) error {
	state, err := s.State(self)
	if err != nil {
		return err
	}
	if len(state.Printers) > 0 || len(state.Devices) > 0 {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	printers := []model.Printer{
		{ID: "local_canon_g3010", SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready", Capabilities: []string{"Color", "A4", "Duplex manual"}},
		{ID: "local_epson_l3210", SystemName: "Epson_L3210", DisplayName: "Epson L3210", Status: "ready", Capabilities: []string{"Color", "A4"}},
	}
	if err := s.ReplaceLocalPrinters(self, printers); err != nil {
		return err
	}
	if err := s.SetPrinterShared("local_canon_g3010", true); err != nil {
		return err
	}
	remotePrinters := []model.Printer{
		{ID: "remote_brother", SystemName: "Brother_HL_L2360D", DisplayName: "Brother HL-L2360D", HostDeviceID: "dev_finance", HostName: "PC-FINANCE-01", OwnerName: "Finance", Address: "192.168.1.42", Source: "remote", Status: "busy", Shared: true, Capabilities: []string{"Mono", "A4", "Duplex"}, UpdatedAt: now},
	}
	for _, p := range remotePrinters {
		caps, _ := json.Marshal(p.Capabilities)
		_, err = s.db.Exec(`INSERT OR REPLACE INTO printers(id, system_name, display_name, host_device_id, host_name, owner_name, address, source, status, shared, is_default, capabilities, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, 'remote', ?, 1, 0, ?, ?)`, p.ID, p.SystemName, p.DisplayName, p.HostDeviceID, p.HostName, p.OwnerName, p.Address, p.Status, string(caps), now)
		if err != nil {
			return err
		}
	}
	devices := []model.Device{
		{ID: "dev_finance", OwnerName: "Finance", Hostname: "PC-FINANCE-01", IP: "192.168.1.42", Address: "https://192.168.1.42:53843", Fingerprint: "C4:8A:17:29:53:11", Status: "online", Access: "allowed", PrinterIDs: []string{"remote_brother"}, LastSeen: now},
		{ID: "dev_admin", OwnerName: "Admin", Hostname: "MAC-ADMIN", IP: "192.168.1.31", Address: "https://192.168.1.31:53843", Fingerprint: "8B:20:94:6D:10:72", Status: "online", Access: "discovered", PrinterIDs: []string{}, LastSeen: now},
	}
	for _, d := range devices {
		if err := s.UpsertDevice(d); err != nil {
			return err
		}
	}
	jobs := []model.Job{
		{ID: "job_demo_1", PrinterID: "remote_brother", PrinterName: "Brother HL-L2360D", OwnerDeviceID: self.ID, OwnerName: self.OwnerName, DocumentName: "Shipping-labels.pdf", Status: "printing", Pages: 12, Copies: 1},
		{ID: "job_demo_2", PrinterID: "local_canon_g3010", PrinterName: "Canon G3010", OwnerDeviceID: "dev_finance", OwnerName: "Finance", DocumentName: "Monthly-report.pdf", Status: "queued", Pages: 8, Copies: 2},
	}
	for _, j := range jobs {
		if err := s.CreateJob(j); err != nil {
			return err
		}
	}
	return nil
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
