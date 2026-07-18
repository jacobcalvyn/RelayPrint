package store

import (
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"errors"
	"strings"
	"time"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
)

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
