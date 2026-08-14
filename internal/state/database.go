package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const (
	databaseName  = "state.db"
	lockName      = "state.lock"
	schemaVersion = 2
)

type Store struct {
	dir string

	mu sync.Mutex
	db *sql.DB
}

func New(dir string) *Store { return &Store{dir: dir} }

func (s *Store) Dir() string { return s.dir }

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func DefaultDir() (string, error) {
	if dir := os.Getenv("VM_STATE_DIR"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config directory: %w", err)
	}
	return filepath.Join(base, "vm"), nil
}

func (s *Store) database() (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db, nil
	}
	db, err := s.initialize()
	if err != nil {
		return nil, err
	}
	s.db = db
	return db, nil
}

func (s *Store) initialize() (*sql.DB, error) {
	if s.dir == "" {
		return nil, errors.New("state directory is empty")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create state directory: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(s.dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open state lock: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, fmt.Errorf("lock state: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) //nolint:errcheck

	databasePath := filepath.Join(s.dir, databaseName)
	databaseExists, err := regularFileExists(databasePath)
	if err != nil {
		return nil, err
	}
	if !databaseExists {
		file, err := os.OpenFile(databasePath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create state database: %w", err)
		}
		if err := file.Close(); err != nil {
			return nil, fmt.Errorf("close new state database: %w", err)
		}
	}
	if err := os.Chmod(databasePath, 0o600); err != nil {
		return nil, fmt.Errorf("secure state database: %w", err)
	}

	db, err := openDatabase(databasePath)
	if err != nil {
		return nil, err
	}
	if err := initializeSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func openDatabase(path string) (*sql.DB, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open state database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open state database: %w", err)
	}
	return db, nil
}

func initializeSchema(db *sql.DB) error {
	ctx := context.Background()
	var exists int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&exists); err != nil {
		return fmt.Errorf("inspect state schema: %w", err)
	}
	if exists != 0 {
		var version int
		if err := db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
			return fmt.Errorf("read state schema version: %w", err)
		}
		if version > schemaVersion {
			return fmt.Errorf("unsupported state database schema version %d", version)
		}
		if version != schemaVersion {
			return fmt.Errorf("incomplete state database schema version %d", version)
		}
		return nil
	}
	var otherTables int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&otherTables); err != nil {
		return fmt.Errorf("inspect empty state database: %w", err)
	}
	if otherTables != 0 {
		return errors.New("state database has tables but no schema migration history")
	}
	return withImmediate(db, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, initialSchema); err != nil {
			return fmt.Errorf("create state schema: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, schemaVersion, formatTime(time.Now())); err != nil {
			return fmt.Errorf("record state schema version: %w", err)
		}
		return nil
	})
}

func withImmediate(db *sql.DB, fn func(*sql.Conn) error) (err error) {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire state database connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return fmt.Errorf("begin state transaction: %w", err)
	}
	defer func() {
		if err != nil {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	if err = fn(conn); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("commit state transaction: %w", err)
	}
	return nil
}

func withRead[T any](db *sql.DB, fn func(sqlRunner) (T, error)) (result T, err error) {
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, fmt.Errorf("begin state read transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	result, err = fn(tx)
	if err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("commit state read transaction: %w", err)
	}
	return result, nil
}

func (s *Store) write(fn func(*sql.Conn) error) error {
	db, err := s.database()
	if err != nil {
		return err
	}
	return withImmediate(db, fn)
}

func regularFileExists(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect state file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("state path %s is not a regular file", path)
	}
	return true, nil
}

const initialSchema = `
CREATE TABLE schema_migrations (
    version INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL
);
CREATE TABLE machines (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    image TEXT NOT NULL,
    disk_path TEXT NOT NULL,
    arch TEXT NOT NULL,
    profile TEXT NOT NULL,
    machine_type TEXT NOT NULL,
    cpu_model TEXT NOT NULL,
    nic_model TEXT NOT NULL,
    firmware TEXT NOT NULL,
    cpus INTEGER NOT NULL,
    memory_mib INTEGER NOT NULL,
    allow_egress INTEGER NOT NULL CHECK (allow_egress IN (0, 1)),
    boot_once_network INTEGER NOT NULL CHECK (boot_once_network IN (0, 1)),
    vsock_cid INTEGER NOT NULL,
    ssh_user TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('stopped', 'running', 'frozen', '')),
    created_at TEXT NOT NULL,
    stack TEXT NOT NULL
);
CREATE UNIQUE INDEX machines_vsock_cid_unique ON machines(vsock_cid) WHERE vsock_cid != 0;
CREATE INDEX machines_created_at ON machines(created_at, id);
CREATE TABLE machine_nics (
    machine_id TEXT NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    network_id TEXT NOT NULL,
    network_name TEXT NOT NULL,
    mac TEXT NOT NULL,
    ip TEXT NOT NULL,
    PRIMARY KEY (machine_id, position),
    UNIQUE (machine_id, network_id),
    UNIQUE (machine_id, network_name)
);
CREATE UNIQUE INDEX machine_nics_network_mac_unique ON machine_nics(network_id, mac) WHERE mac != '';
CREATE UNIQUE INDEX machine_nics_network_ip_unique ON machine_nics(network_id, ip) WHERE ip != '';
CREATE TABLE machine_runtimes (
    machine_id TEXT PRIMARY KEY REFERENCES machines(id) ON DELETE CASCADE,
    pid_file TEXT NOT NULL,
    qmp_path TEXT NOT NULL,
    log_path TEXT NOT NULL,
    boot_id TEXT NOT NULL,
    guest_agent_path TEXT NOT NULL,
    serial_path TEXT NOT NULL,
    namespace_pid INTEGER NOT NULL
);
CREATE TABLE machine_runtime_nics (
    machine_id TEXT NOT NULL REFERENCES machine_runtimes(machine_id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    network_id TEXT NOT NULL,
    tap TEXT NOT NULL,
    PRIMARY KEY (machine_id, position)
);
CREATE TABLE machine_probe_configs (
    machine_id TEXT PRIMARY KEY REFERENCES machines(id) ON DELETE CASCADE,
    image_probes_json TEXT,
    probe_override_json TEXT,
    probes_json TEXT
);
CREATE TABLE machine_observations (
    machine_id TEXT NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
    slot TEXT NOT NULL CHECK (slot IN ('readiness', 'health')),
    kind TEXT NOT NULL,
    status TEXT NOT NULL,
    observed_at TEXT NOT NULL,
    boot_id TEXT NOT NULL,
    exit_code INTEGER,
    detail TEXT NOT NULL,
    PRIMARY KEY (machine_id, slot)
);
CREATE TABLE networks (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    bridge TEXT NOT NULL,
    mtu INTEGER NOT NULL,
    created_at TEXT NOT NULL,
    stack TEXT NOT NULL
);
CREATE INDEX networks_created_at ON networks(created_at, id);
CREATE TABLE images (
    id TEXT PRIMARY KEY,
    tag TEXT NOT NULL UNIQUE,
    disk_path TEXT NOT NULL,
    format TEXT NOT NULL,
    arch TEXT NOT NULL,
    cpus INTEGER NOT NULL,
    memory_mib INTEGER NOT NULL,
    boot_once_network INTEGER NOT NULL CHECK (boot_once_network IN (0, 1)),
    ssh_user TEXT NOT NULL,
    probes_json TEXT,
    created_at TEXT NOT NULL
);
CREATE INDEX images_created_at ON images(created_at, id);
`
