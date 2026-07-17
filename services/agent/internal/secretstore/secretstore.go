package secretstore

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const keySize = 32

// MasterKey returns an installation-scoped key protected by the operating
// system credential vault. RELAYPRINT_SECRET_BACKEND=file is reserved for
// isolated tests and unsupported platforms.
func MasterKey(dataDir string) ([]byte, error) {
	if strings.EqualFold(os.Getenv("RELAYPRINT_SECRET_BACKEND"), "file") {
		return fileMasterKey(dataDir)
	}
	return platformMasterKey(dataDir)
}

func newKey() ([]byte, error) {
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}
	return key, nil
}

func decodeKey(value string) ([]byte, error) {
	key, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil || len(key) != keySize {
		return nil, errors.New("stored master key is invalid")
	}
	return key, nil
}

func encodeKey(key []byte) string {
	return base64.RawStdEncoding.EncodeToString(key)
}

func decodeStoredKey(value []byte) ([]byte, error) {
	if len(value) == keySize {
		key := make([]byte, keySize)
		copy(key, value)
		return key, nil
	}
	return decodeKey(string(value))
}

func fileMasterKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "master-key")
	value, err := os.ReadFile(path)
	if err == nil {
		return decodeKey(string(value))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read master key: %w", err)
	}
	key, err := newKey()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create secret directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		value, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, fmt.Errorf("read concurrently created master key: %w", readErr)
		}
		return decodeKey(string(value))
	}
	if err != nil {
		return nil, fmt.Errorf("create master key: %w", err)
	}
	defer file.Close()
	if _, err := file.WriteString(encodeKey(key)); err != nil {
		return nil, fmt.Errorf("write master key: %w", err)
	}
	return key, nil
}
