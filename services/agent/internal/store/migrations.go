package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type schemaMigration struct {
	version int
	apply   func(*sql.Tx) error
}

var schemaMigrations = []schemaMigration{
	{version: 1, apply: createCurrentSchema},
	{version: 2, apply: addLegacyColumns},
	{version: 3, apply: normalizeLegacyState},
	{version: 4, apply: addPrintProfileColumns},
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS schema_migrations (
  version INTEGER PRIMARY KEY,
  applied_at TEXT NOT NULL
)`); err != nil {
		return fmt.Errorf("create schema migration table: %w", err)
	}
	for _, migration := range schemaMigrations {
		var applied int
		err := s.db.QueryRow(`SELECT 1 FROM schema_migrations WHERE version = ?`, migration.version).Scan(&applied)
		if err == nil {
			continue
		}
		if !isNoRows(err) {
			return fmt.Errorf("read schema migration %d: %w", migration.version, err)
		}
		tx, err := s.db.Begin()
		if err != nil {
			return fmt.Errorf("begin schema migration %d: %w", migration.version, err)
		}
		if err := migration.apply(tx); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply schema migration %d: %w", migration.version, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`, migration.version, time.Now().UTC().Format(time.RFC3339)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record schema migration %d: %w", migration.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit schema migration %d: %w", migration.version, err)
		}
	}
	return s.reconcileInvariantState()
}

func (s *Store) reconcileInvariantState() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := normalizeLegacyState(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func createCurrentSchema(tx *sql.Tx) error {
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
  print_profile TEXT NOT NULL DEFAULT '{}',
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
  print_ticket TEXT NOT NULL DEFAULT '{}',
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
	_, err := tx.Exec(schema)
	return err
}

func addPrintProfileColumns(tx *sql.Tx) error {
	columns := []struct {
		table      string
		name       string
		definition string
	}{
		{table: "printers", name: "print_profile", definition: "TEXT NOT NULL DEFAULT '{}'"},
		{table: "jobs", name: "print_ticket", definition: "TEXT NOT NULL DEFAULT '{}'"},
	}
	for _, column := range columns {
		exists, err := columnExists(tx, column.table, column.name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		query := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", column.table, column.name, column.definition)
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}
	return nil
}

func addLegacyColumns(tx *sql.Tx) error {
	columns := []struct {
		table      string
		name       string
		definition string
	}{
		{table: "printers", name: "ipp_uri", definition: "TEXT NOT NULL DEFAULT ''"},
		{table: "printers", name: "remote_token", definition: "TEXT NOT NULL DEFAULT ''"},
		{table: "jobs", name: "native_job_id", definition: "TEXT NOT NULL DEFAULT ''"},
		{table: "devices", name: "catalog_token", definition: "TEXT NOT NULL DEFAULT ''"},
		{table: "devices", name: "public_key", definition: "TEXT NOT NULL DEFAULT ''"},
	}
	for _, column := range columns {
		exists, err := columnExists(tx, column.table, column.name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		query := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", column.table, column.name, column.definition)
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}
	return nil
}

func normalizeLegacyState(tx *sql.Tx) error {
	statements := []string{
		`UPDATE devices SET access = 'discovered' WHERE access = 'pending'`,
		`UPDATE printer_grants SET revoked = 1 WHERE revoked = 0 AND device_id IN (SELECT id FROM devices WHERE access = 'blocked')`,
		`UPDATE devices SET address = '' WHERE address <> '' AND (address <> TRIM(address) OR SUBSTR(address, 1, 8) <> 'https://')`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}

func columnExists(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
