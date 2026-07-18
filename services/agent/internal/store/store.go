package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"relayprint/services/agent/internal/secretstore"
)

type Store struct {
	db        *sql.DB
	secretKey []byte
}

var (
	ErrActiveJobLimit          = errors.New("active job limit reached")
	ErrDeviceNotAllowed        = errors.New("device is not allowed")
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
