package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
)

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
