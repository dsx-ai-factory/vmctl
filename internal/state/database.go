package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

const (
	databaseName = "state.db"
	lockName     = "state.lock"
)

type Store struct {
	dir string

	mu sync.Mutex
	db *sql.DB
}

type sudoOwner struct {
	uid int
	gid int
}

func New(dir string) *Store {
	if dir != "" {
		if absolute, err := filepath.Abs(dir); err == nil {
			dir = absolute
		}
	}
	return &Store{dir: dir}
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	if ownershipErr := s.restoreSudoOwnership(); err == nil {
		err = ownershipErr
	}
	return err
}

func DefaultDir() (string, error) {
	if dir := os.Getenv("VM_STATE_DIR"); dir != "" {
		return dir, nil
	}
	if owner, ok := invokingSudoOwner(); ok {
		invokingUser, err := user.LookupId(strconv.Itoa(owner.uid))
		if err != nil {
			return "", fmt.Errorf("locate invoking user for state directory: %w", err)
		}
		if invokingUser.HomeDir == "" {
			return "", errors.New("invoking user has no home directory")
		}
		return filepath.Join(invokingUser.HomeDir, ".config", "vm"), nil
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
	directoryExisted := true
	if _, err := os.Stat(s.dir); errors.Is(err, os.ErrNotExist) {
		directoryExisted = false
	} else if err != nil {
		return nil, fmt.Errorf("inspect state directory: %w", err)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create state directory: %w", err)
	}
	if !directoryExisted {
		if owner, ok := invokingSudoOwner(); ok {
			if err := os.Chown(s.dir, owner.uid, owner.gid); err != nil {
				return nil, fmt.Errorf("restore state directory ownership: %w", err)
			}
		}
	}
	if owner, ok := invokingSudoOwner(); ok {
		info, err := os.Stat(s.dir)
		if err != nil {
			return nil, fmt.Errorf("inspect state directory ownership: %w", err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != owner.uid {
			return nil, fmt.Errorf("refuse sudo state directory %s not owned by invoking user", s.dir)
		}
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
	if err := s.restoreSudoOwnership(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func invokingSudoOwner() (sudoOwner, bool) {
	if os.Geteuid() != 0 {
		return sudoOwner{}, false
	}
	uid, uidErr := strconv.Atoi(os.Getenv("SUDO_UID"))
	gid, gidErr := strconv.Atoi(os.Getenv("SUDO_GID"))
	if uidErr != nil || gidErr != nil || uid <= 0 || gid < 0 {
		return sudoOwner{}, false
	}
	return sudoOwner{uid: uid, gid: gid}, true
}

func (s *Store) restoreSudoOwnership() error {
	owner, ok := invokingSudoOwner()
	if !ok || s.dir == "" {
		return nil
	}
	for _, name := range []string{lockName, databaseName, databaseName + "-wal", databaseName + "-shm"} {
		path := filepath.Join(s.dir, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect state ownership for %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refuse to change ownership of non-regular state path %s", path)
		}
		if err := os.Chown(path, owner.uid, owner.gid); err != nil {
			return fmt.Errorf("restore state ownership for %s: %w", path, err)
		}
	}
	return nil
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
	var legacy, gooseTable int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&legacy); err != nil {
		return fmt.Errorf("inspect legacy state schema: %w", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'goose_db_version'`).Scan(&gooseTable); err != nil {
		return fmt.Errorf("inspect Goose state schema: %w", err)
	}
	if legacy != 0 && gooseTable == 0 {
		var version int
		if err := db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
			return fmt.Errorf("read legacy state schema version: %w", err)
		}
		if version != 1 {
			return fmt.Errorf("unsupported legacy state database schema version %d", version)
		}
	}
	if legacy == 0 && gooseTable == 0 {
		var otherTables int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&otherTables); err != nil {
			return fmt.Errorf("inspect empty state database: %w", err)
		}
		if otherTables != 0 {
			return errors.New("state database has tables but no migration history")
		}
	}
	migrationFS, err := migrations()
	if err != nil {
		return fmt.Errorf("open embedded state migrations: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrationFS)
	if err != nil {
		return fmt.Errorf("initialize state migrations: %w", err)
	}
	sources := provider.ListSources()
	if len(sources) == 0 {
		return errors.New("state database has no embedded migrations")
	}
	targetVersion := sources[len(sources)-1].Version
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("migrate state database: %w", err)
	}
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read state database migration version: %w", err)
	}
	if version != targetVersion {
		return fmt.Errorf("incomplete state database migration version %d, want %d", version, targetVersion)
	}
	return nil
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
