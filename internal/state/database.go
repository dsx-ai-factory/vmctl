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
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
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
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state database cleanup failed", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(s.dir, databaseName)}, {Label: "stage", Value: "close database or restore invoking-user ownership"}, {Label: "reason", Value: normalizedDatabaseReason(err)}}, Cause: err}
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
			return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "default state directory cannot be determined", Fields: []diagnostic.Field{{Label: "reason", Value: "invoking user could not be identified"}}, Hint: "specify a directory with '--state-dir <path>'", Cause: err}
		}
		if invokingUser.HomeDir == "" {
			return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "default state directory cannot be determined", Fields: []diagnostic.Field{{Label: "reason", Value: "invoking user has no home directory"}}, Hint: "specify a directory with '--state-dir <path>'"}
		}
		return filepath.Join(invokingUser.HomeDir, ".config", "vm"), nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "default state directory cannot be determined", Fields: []diagnostic.Field{{Label: "reason", Value: "user configuration directory is unavailable"}}, Hint: "specify a directory with '--state-dir <path>'", Cause: err}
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
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "state directory path is required", Fields: []diagnostic.Field{{Label: "option", Value: "--state-dir"}, {Label: "expected", Value: "a non-empty path"}}}
	}
	directoryExisted := true
	if info, err := os.Stat(s.dir); errors.Is(err, os.ErrNotExist) {
		directoryExisted = false
	} else if err != nil {
		return nil, statePathError("state directory cannot be accessed", s.dir, err)
	} else if !info.IsDir() {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "expected a state directory", Fields: []diagnostic.Field{{Label: "expected path", Value: s.dir}, {Label: "found", Value: fileType(info)}}, Hint: "choose a directory with '--state-dir <path>'"}
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, statePathError("state directory cannot be created", s.dir, err)
	}
	if !directoryExisted {
		if owner, ok := invokingSudoOwner(); ok {
			if err := os.Chown(s.dir, owner.uid, owner.gid); err != nil {
				return nil, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state directory ownership cannot be secured", Fields: []diagnostic.Field{{Label: "expected path", Value: s.dir}, {Label: "reason", Value: normalizedFilesystemReason(err)}}, Cause: err}
			}
		}
	}
	if owner, ok := invokingSudoOwner(); ok {
		info, err := os.Stat(s.dir)
		if err != nil {
			return nil, statePathError("state directory cannot be accessed", s.dir, err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != owner.uid {
			return nil, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state directory is not owned by the invoking user", Fields: []diagnostic.Field{{Label: "expected path", Value: s.dir}, {Label: "expected owner", Value: strconv.Itoa(owner.uid)}, {Label: "observed owner", Value: strconv.FormatUint(uint64(stat.Uid), 10)}}, Hint: "correct the directory ownership before running vm with sudo"}
		}
	}
	lock, err := os.OpenFile(filepath.Join(s.dir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, statePathError("state lock cannot be opened", filepath.Join(s.dir, lockName), err)
	}
	defer lock.Close()
	lockDeadline := time.Now().Add(5 * time.Second)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(lockDeadline) {
			return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state database is busy", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(s.dir, lockName)}, {Label: "timeout", Value: "5s"}}, Hint: "wait for the other vm operation to finish and retry", Cause: err}
		}
		time.Sleep(25 * time.Millisecond)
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
			return nil, statePathError("state database cannot be created", databasePath, err)
		}
		if err := file.Close(); err != nil {
			return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state database cannot be created", Fields: []diagnostic.Field{{Label: "expected path", Value: databasePath}, {Label: "reason", Value: normalizedFilesystemReason(err)}}, Cause: err}
		}
	}
	if err := os.Chmod(databasePath, 0o600); err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state database permissions cannot be secured", Fields: []diagnostic.Field{{Label: "expected path", Value: databasePath}, {Label: "expected permissions", Value: "0600"}, {Label: "reason", Value: normalizedFilesystemReason(err)}}, Cause: err}
	}

	db, err := openDatabase(databasePath)
	if err != nil {
		return nil, err
	}
	if err := initializeSchemaAt(db, databasePath); err != nil {
		db.Close()
		var structured *diagnostic.Error
		if errors.As(err, &structured) {
			return nil, err
		}
		return nil, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "state database migration failed", Fields: []diagnostic.Field{{Label: "source", Value: databasePath}}, Hint: "preserve the database and retry with a compatible vm version", Cause: err}
	}
	if err := s.restoreSudoOwnership(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func statePathError(summary, path string, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
	}
	hint := "verify ownership and permissions for the state directory"
	if strings.Contains(summary, "directory") {
		hint = "choose a writable directory or correct its ownership and permissions"
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "reason", Value: normalizedFilesystemReason(cause)}}, Hint: hint, Cause: cause}
}

func normalizedFilesystemReason(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.Is(err, syscall.ENOSPC):
		return "filesystem is full"
	case errors.Is(err, syscall.EROFS):
		return "filesystem is read-only"
	default:
		return "filesystem error"
	}
}

func normalizedDatabaseReason(err error) string {
	message := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.Is(err, syscall.ENOSPC):
		return "filesystem is full"
	case errors.Is(err, syscall.EROFS):
		return "filesystem is read-only"
	case strings.Contains(message, "busy") || strings.Contains(message, "locked"):
		return "database is busy"
	case strings.Contains(message, "not a database") || strings.Contains(message, "malformed") || strings.Contains(message, "corrupt"):
		return "database is corrupt"
	default:
		return "database is unavailable"
	}
}

func fileType(info os.FileInfo) string {
	switch {
	case info.IsDir():
		return "directory"
	case info.Mode().IsRegular():
		return "regular file"
	case info.Mode()&os.ModeSymlink != 0:
		return "symbolic link"
	default:
		return "special file"
	}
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
			return statePathError("state file cannot be accessed", path, err)
		}
		if !info.Mode().IsRegular() {
			return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "state file has an unsafe type", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "expected type", Value: "regular file"}, {Label: "found", Value: fileType(info)}}, Hint: "inspect the state directory before retrying"}
		}
		if err := os.Chown(path, owner.uid, owner.gid); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state database cleanup failed", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "stage", Value: "restore invoking-user ownership"}, {Label: "reason", Value: normalizedFilesystemReason(err)}}, Cause: err}
		}
	}
	return nil
}

func openDatabase(path string) (*sql.DB, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, databaseOpenError(path, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, databaseOpenError(path, err)
	}
	return db, nil
}

func databaseOpenError(path string, cause error) error {
	reason := normalizedDatabaseReason(cause)
	if reason == "database is corrupt" {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "state database is invalid", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "problem", Value: "file is not a SQLite database"}}, Hint: "restore a valid state database or move this file aside to create new state", Cause: cause}
	}
	code := diagnostic.CodeUnavailable
	if reason == "permission denied" {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: "state database cannot be opened", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "reason", Value: reason}}, Hint: "verify ownership and permissions for the state directory", Cause: cause}
}

func initializeSchema(db *sql.DB) error { return initializeSchemaAt(db, databaseName) }

func initializeSchemaAt(db *sql.DB, path string) error {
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
			return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "legacy state database version is not supported", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "database version", Value: strconv.Itoa(version)}, {Label: "supported legacy version", Value: "1"}}, Hint: "migrate the database with a compatible older vm version first"}
		}
	}
	if legacy == 0 && gooseTable == 0 {
		var otherTables int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&otherTables); err != nil {
			return fmt.Errorf("inspect empty state database: %w", err)
		}
		if otherTables != 0 {
			return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "state database schema is not recognized", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "problem", Value: "migration history is missing"}}, Hint: "restore the database from a compatible vm installation"}
		}
	}
	migrationFS, err := migrations()
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "this vm executable is incomplete", Fields: []diagnostic.Field{{Label: "missing component", Value: "embedded state migrations"}}, Hint: "reinstall or rebuild vm", Cause: err}
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrationFS)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "this vm executable is incomplete", Fields: []diagnostic.Field{{Label: "missing component", Value: "embedded state migrations"}}, Hint: "reinstall or rebuild vm", Cause: err}
	}
	sources := provider.ListSources()
	if len(sources) == 0 {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "this vm executable is incomplete", Fields: []diagnostic.Field{{Label: "missing component", Value: "embedded state migrations"}}, Hint: "reinstall or rebuild vm"}
	}
	targetVersion := sources[len(sources)-1].Version
	if _, err := provider.Up(ctx); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "state database migration failed", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "target version", Value: strconv.FormatInt(targetVersion, 10)}}, Hint: "preserve the database and retry with a compatible vm version", Cause: err}
	}
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read state database migration version: %w", err)
	}
	if version != targetVersion {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "state database migration is incomplete", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "observed version", Value: strconv.FormatInt(version, 10)}, {Label: "expected version", Value: strconv.FormatInt(targetVersion, 10)}}, Hint: "preserve the database and retry with a compatible vm version"}
	}
	return nil
}

func withImmediate(db *sql.DB, fn func(*sql.Conn) error) (err error) {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return stateUpdateError("open transaction", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return stateUpdateError("begin transaction", err)
	}
	defer func() {
		if err != nil {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	if err = fn(conn); err != nil {
		return stateUpdateError("apply transaction", err)
	}
	if _, err = conn.ExecContext(ctx, `COMMIT`); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "saved state update could not be committed", Fields: []diagnostic.Field{{Label: "operation", Value: "commit transaction"}, {Label: "reason", Value: normalizedDatabaseReason(err)}}, Hint: databaseRecoveryHint(err), Cause: err}
	}
	return nil
}

func withRead[T any](db *sql.DB, fn func(sqlRunner) (T, error)) (result T, err error) {
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, stateReadError("begin transaction", err)
	}
	defer tx.Rollback() //nolint:errcheck
	result, err = fn(tx)
	if err != nil {
		return result, stateReadError("read records", err)
	}
	if err := tx.Commit(); err != nil {
		return result, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "saved state read could not be completed", Fields: []diagnostic.Field{{Label: "operation", Value: "finish read transaction"}, {Label: "reason", Value: normalizedDatabaseReason(err)}}, Hint: databaseRecoveryHint(err), Cause: err}
	}
	return result, nil
}

func stateUpdateError(operation string, cause error) error {
	var structured *diagnostic.Error
	if errors.As(cause, &structured) {
		return cause
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "saved state cannot be updated", Fields: []diagnostic.Field{{Label: "operation", Value: operation}, {Label: "reason", Value: normalizedDatabaseReason(cause)}}, Hint: databaseRecoveryHint(cause), Cause: cause}
}

func stateReadError(operation string, cause error) error {
	var structured *diagnostic.Error
	if errors.As(cause, &structured) {
		return cause
	}
	if message := strings.ToLower(cause.Error()); strings.Contains(message, "decode") || strings.Contains(message, "invalid") {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "saved state is invalid", Fields: []diagnostic.Field{{Label: "invalid field", Value: "database row"}}, Hint: "restore the state database from a valid backup", Cause: cause}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "saved state cannot be read", Fields: []diagnostic.Field{{Label: "operation", Value: operation}, {Label: "reason", Value: normalizedDatabaseReason(cause)}}, Hint: databaseRecoveryHint(cause), Cause: cause}
}

func databaseRecoveryHint(err error) string {
	switch normalizedDatabaseReason(err) {
	case "database is busy":
		return "wait for the other vm operation to finish and retry"
	case "filesystem is full":
		return "free space on the state filesystem and retry"
	case "filesystem is read-only":
		return "make the state filesystem writable and retry"
	default:
		return "retry the operation"
	}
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
		return false, statePathError("state database cannot be accessed", path, err)
	}
	if !info.Mode().IsRegular() {
		return false, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "expected a state database file", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "found", Value: fileType(info)}}, Hint: "inspect the state directory before retrying"}
	}
	return true, nil
}
