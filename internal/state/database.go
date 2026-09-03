// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	_ "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	databaseName = "state.db"
	lockName     = "state.lock"
)

type Store struct {
	dir string

	mu        sync.Mutex
	accessMu  sync.Mutex
	db        *sql.DB
	directory *os.File
	lock      *os.File
	config    vmdconfig.VMDConfig

	resolveSudoOwner func() (sudoOwner, bool, error)
	chownFile        stateFileChown
	backupMigration  schemaMigrationBackup
}

type schemaMigrationBackup func(sourceVersion, targetVersion int64) (string, error)

type sudoOwner struct {
	uid int
	gid int
}

func New(dir string, configs ...vmdconfig.VMDConfig) (*Store, error) {
	store, err := newStore(dir, filepath.Abs)
	if err != nil {
		return nil, err
	}
	if len(configs) > 0 && configs[0] != (vmdconfig.VMDConfig{}) {
		if err := configs[0].Validate(); err != nil {
			return nil, err
		}
		store.config = configs[0]
	}
	return store, nil
}

func newStore(dir string, absolutePath func(string) (string, error)) (*Store, error) {
	if dir != "" {
		absolute, err := absolutePath(dir)
		if err != nil {
			return nil, &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "state directory path cannot be resolved",
				Fields: []diagnostic.Field{{Label: "received path", Value: dir}}, Cause: err,
			}
		}
		dir = absolute
	}
	return &Store{dir: dir, config: vmdconfig.Default()}, nil
}

// MustNew handles construction failure by panicking. It is intended for test
// setup where a path-resolution failure makes the test environment unusable.
func MustNew(dir string, configs ...vmdconfig.VMDConfig) *Store {
	store, err := New(dir, configs...)
	if err != nil {
		panic(err)
	}
	return store
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) databaseLockTimeout() time.Duration {
	timeout := s.config.DatabaseLockTimeout
	if timeout <= 0 {
		timeout = vmdconfig.Default().DatabaseLockTimeout
	}
	return timeout
}

func (s *Store) Close() error {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	var cleanup []error
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			cleanup = append(cleanup, stateDatabaseCleanupError("close database", filepath.Join(s.dir, databaseName), err))
		}
		s.db = nil
	}
	if s.directory != nil {
		owner, sudo, ownerErr := s.sudoOwnership()
		if ownerErr != nil {
			cleanup = append(cleanup, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "invoking user identity is invalid", Fields: []diagnostic.Field{{Label: "source", Value: "SUDO_UID and SUDO_GID"}}, Cause: ownerErr})
		} else if ownershipErr := restoreStateOwnership(s.directory, s.dir, owner, sudo, s.stateFileChown()); ownershipErr != nil {
			cleanup = append(cleanup, ownershipErr)
		}
	}
	if s.directory != nil {
		if err := s.directory.Close(); err != nil {
			cleanup = append(cleanup, stateFilesystemCleanupError("close state directory", s.dir, err))
		}
		s.directory = nil
	}
	if s.lock != nil {
		if err := s.lock.Close(); err != nil {
			cleanup = append(cleanup, stateFilesystemCleanupError("close state lock", filepath.Join(s.dir, lockName), err))
		}
		s.lock = nil
	}
	return combineStateCleanupErrors(cleanup)
}

func DefaultDir() (string, error) {
	if dir := os.Getenv("VM_STATE_DIR"); dir != "" {
		return dir, nil
	}
	owner, ok, err := invokingSudoOwner()
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "default state directory cannot be determined", Fields: []diagnostic.Field{{Label: "reason", Value: "invoking user identity is invalid"}}, Hint: "specify a directory with '--state-dir <path>'", Cause: err}
	}
	if ok {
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

func (s *Store) database(ctx context.Context) (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db, nil
	}
	db, err := s.initialize(ctx)
	if err != nil {
		return nil, err
	}
	s.db = db
	return db, nil
}

func (s *Store) initialize(ctx context.Context) (database *sql.DB, returnErr error) {
	if s.dir == "" {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "state directory path is required", Fields: []diagnostic.Field{{Label: "option", Value: "--state-dir"}, {Label: "expected", Value: "a non-empty path"}}}
	}
	owner, sudo, err := s.sudoOwnership()
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "invoking user identity is invalid", Fields: []diagnostic.Field{{Label: "source", Value: "SUDO_UID and SUDO_GID"}}, Cause: err}
	}
	directory, _, err := openStateDirectory(s.dir, owner, sudo)
	if err != nil {
		return nil, err
	}
	keepDirectory := false
	var lock, databaseFile *os.File
	keepLock := false
	locked := false
	ownershipRestored := !sudo
	defer func() {
		var cleanupErrors []error
		if !ownershipRestored {
			cleanupErrors = append(cleanupErrors, restoreStateOwnership(directory, s.dir, owner, true, s.stateFileChown()))
		}
		if databaseFile != nil {
			cleanupErrors = append(cleanupErrors, databaseFile.Close())
		}
		if locked {
			cleanupErrors = append(cleanupErrors, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
		}
		if lock != nil && !keepLock {
			cleanupErrors = append(cleanupErrors, lock.Close())
		}
		if !keepDirectory {
			cleanupErrors = append(cleanupErrors, directory.Close())
		}
		cleanupErr := errors.Join(cleanupErrors...)
		if cleanupErr == nil {
			return
		}
		cleanup := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state database initialization cleanup failed", Fields: []diagnostic.Field{{Label: "expected path", Value: s.dir}, {Label: "stage", Value: "close initialization files or release the state lock"}}, Cause: cleanupErr}
		if returnErr != nil {
			returnErr = diagnostic.WithRelated(returnErr, cleanup)
			return
		}
		if database != nil {
			cleanup = diagnostic.WithRelated(cleanup, database.Close()).(*diagnostic.Error)
			database = nil
		}
		if keepDirectory {
			cleanup = diagnostic.WithRelated(cleanup, directory.Close()).(*diagnostic.Error)
			keepDirectory = false
			s.directory = nil
		}
		if keepLock {
			cleanup = diagnostic.WithRelated(cleanup, lock.Close()).(*diagnostic.Error)
			keepLock = false
			s.lock = nil
		}
		returnErr = cleanup
	}()
	if sudo {
		info, err := directory.Stat()
		if err != nil {
			return nil, statePathError("state directory cannot be accessed", s.dir, err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != owner.uid {
			return nil, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state directory is not owned by the invoking user", Fields: []diagnostic.Field{{Label: "expected path", Value: s.dir}, {Label: "expected owner", Value: strconv.Itoa(owner.uid)}, {Label: "observed owner", Value: strconv.FormatUint(uint64(stat.Uid), 10)}}, Hint: "correct the directory ownership before running vm with sudo"}
		}
	}
	lock, err = openStateFile(directory, s.dir, lockName, "state lock cannot be opened", syscall.O_CREAT|syscall.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lock.Chmod(0o600); err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state lock permissions cannot be secured", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(s.dir, lockName)}, {Label: "expected permissions", Value: "0600"}, {Label: "reason", Value: normalizedFilesystemReason(err)}}, Cause: err}
	}
	lockTimeout := s.databaseLockTimeout()
	lockDeadline := time.Now().Add(lockTimeout)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			locked = true
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(lockDeadline) {
			return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state database is busy", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(s.dir, lockName)}, {Label: "configured timeout", Value: lockTimeout.String()}}, Hint: "wait for the other vm operation to finish and retry", Cause: err}
		}
		select {
		case <-ctx.Done():
			return nil, statePathError("state database lock wait was canceled", filepath.Join(s.dir, lockName), ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
	if err := validateOptionalStateFiles(directory, s.dir, databaseName+"-wal", databaseName+"-shm"); err != nil {
		return nil, err
	}
	databasePath := filepath.Join(s.dir, databaseName)
	databaseFile, err = openStateFile(directory, s.dir, databaseName, "state database cannot be opened", syscall.O_CREAT|syscall.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := databaseFile.Chmod(0o600); err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state database permissions cannot be secured", Fields: []diagnostic.Field{{Label: "expected path", Value: databasePath}, {Label: "expected permissions", Value: "0600"}, {Label: "reason", Value: normalizedFilesystemReason(err)}}, Cause: err}
	}
	databaseInfo, err := databaseFile.Stat()
	if err != nil {
		return nil, statePathError("state database cannot be accessed", databasePath, err)
	}

	db, err := openDatabaseAt(ctx, stateDatabaseAccessPath(directory), databasePath, databaseInfo.Size() != 0)
	if err != nil {
		return nil, err
	}
	backupMigration := s.backupMigration
	if backupMigration == nil {
		backupMigration = func(sourceVersion, targetVersion int64) (string, error) {
			return createMigrationBackup(ctx, db, directory, s.dir, sourceVersion, targetVersion, owner, sudo, s.stateFileChown())
		}
	}
	if err := initializeSchemaAt(ctx, db, databasePath, backupMigration); err != nil {
		closeErr := db.Close()
		if diagnostic.Primary(err) != nil {
			return nil, diagnostic.WithRelated(err, closeErr)
		}
		primary := &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "state database migration failed", Fields: []diagnostic.Field{{Label: "source", Value: databasePath}}, Hint: "preserve the database and retry with a compatible vm version", Cause: err}
		return nil, diagnostic.WithRelated(primary, closeErr)
	}
	if err := validateOptionalStateFiles(directory, s.dir, databaseName, databaseName+"-wal", databaseName+"-shm"); err != nil {
		return nil, diagnostic.WithRelated(err, db.Close())
	}
	if err := restoreStateOwnership(directory, s.dir, owner, sudo, s.stateFileChown()); err != nil {
		return nil, diagnostic.WithRelated(err, db.Close())
	}
	ownershipRestored = true
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		return nil, diagnostic.WithRelated(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state database lock cannot be released after initialization", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(s.dir, lockName)}}, Cause: err}, db.Close())
	}
	locked = false
	s.directory = directory
	s.lock = lock
	keepDirectory = true
	keepLock = true
	database = db
	return database, nil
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
	type sqliteErrorCoder interface {
		Code() int
	}
	var sqliteError sqliteErrorCoder
	if errors.As(err, &sqliteError) && sqliteError.Code() == sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY {
		return "foreign key constraint failed"
	}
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

func invokingSudoOwner() (sudoOwner, bool, error) {
	return parseSudoOwner(os.Geteuid(), os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID"))
}

func parseSudoOwner(effectiveUID int, rawUID, rawGID string) (sudoOwner, bool, error) {
	if effectiveUID != 0 {
		return sudoOwner{}, false, nil
	}
	if rawUID == "" && rawGID == "" {
		return sudoOwner{}, false, nil
	}
	uid, uidErr := strconv.Atoi(rawUID)
	gid, gidErr := strconv.Atoi(rawGID)
	if uidErr != nil || gidErr != nil || uid <= 0 || gid < 0 {
		cause := errors.Join(uidErr, gidErr)
		if cause == nil {
			cause = errors.New("sudo identity values are out of range")
		}
		return sudoOwner{}, false, fmt.Errorf("parse SUDO_UID %q and SUDO_GID %q: %w", rawUID, rawGID, cause)
	}
	return sudoOwner{uid: uid, gid: gid}, true, nil
}

type stateFileChown func(*os.File, int, int) error

func chownStateFile(file *os.File, uid, gid int) error {
	return file.Chown(uid, gid)
}

func (s *Store) sudoOwnership() (sudoOwner, bool, error) {
	if s.resolveSudoOwner != nil {
		return s.resolveSudoOwner()
	}
	return invokingSudoOwner()
}

func (s *Store) stateFileChown() stateFileChown {
	if s.chownFile != nil {
		return s.chownFile
	}
	return chownStateFile
}

func restoreStateOwnership(directory *os.File, stateDir string, owner sudoOwner, restore bool, chown stateFileChown) error {
	if !restore || stateDir == "" || directory == nil {
		return nil
	}
	var failures []error
	for _, name := range []string{lockName, databaseName, databaseName + "-wal", databaseName + "-shm"} {
		path := filepath.Join(stateDir, name)
		file, err := openOptionalStateFile(directory, stateDir, name)
		if file == nil && err == nil {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if err := chown(file, owner.uid, owner.gid); err != nil {
			primary := &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state database cleanup failed", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "stage", Value: "restore invoking-user ownership"}, {Label: "reason", Value: normalizedFilesystemReason(err)}}, Cause: err}
			failures = append(failures, diagnostic.WithRelated(primary, file.Close()))
			continue
		}
		if err := file.Close(); err != nil {
			failures = append(failures, statePathError("state file cannot be accessed", path, err))
		}
	}
	return combineStateCleanupErrors(failures)
}

func stateDatabaseCleanupError(stage, path string, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: "state database cleanup failed", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "stage", Value: stage}, {Label: "reason", Value: normalizedDatabaseReason(cause)}}, Cause: cause}
}

func stateFilesystemCleanupError(stage, path string, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: "state database cleanup failed", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "stage", Value: stage}, {Label: "reason", Value: normalizedFilesystemReason(cause)}}, Cause: cause}
}

func combineStateCleanupErrors(cleanup []error) error {
	if len(cleanup) == 0 {
		return nil
	}
	return diagnostic.WithRelated(cleanup[0], cleanup[1:]...)
}

func openDatabase(ctx context.Context, path string) (*sql.DB, error) {
	return openDatabaseAt(ctx, path, path, true)
}

func openDatabaseAt(ctx context.Context, accessPath, displayPath string, checkIntegrity bool) (*sql.DB, error) {
	dsn := "file:" + filepath.ToSlash(accessPath) + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, databaseOpenError(displayPath, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		return nil, diagnostic.WithRelated(databaseOpenError(displayPath, err), db.Close())
	}
	if checkIntegrity {
		if err := verifyDatabaseIntegrity(ctx, db, displayPath); err != nil {
			return nil, diagnostic.WithRelated(err, db.Close())
		}
	}
	return db, nil
}

func databaseOpenError(path string, cause error) error {
	reason := normalizedDatabaseReason(cause)
	if reason == "database is corrupt" {
		return stateDatabaseCorruptionError(path, "open database", cause, nil)
	}
	code := diagnostic.CodeUnavailable
	if reason == "permission denied" {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: "state database cannot be opened", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "reason", Value: reason}}, Hint: "verify ownership and permissions for the state directory", Cause: cause}
}

func verifyDatabaseIntegrity(ctx context.Context, db *sql.DB, path string) error {
	rows, err := db.QueryContext(ctx, `PRAGMA quick_check(10)`)
	if err != nil {
		return databaseIntegrityCheckFailure(path, "run SQLite quick check", err)
	}
	var problems []string
	for rows.Next() {
		var problem string
		if err := rows.Scan(&problem); err != nil {
			readErr := databaseIntegrityCheckFailure(path, "read SQLite quick check result", err)
			return diagnostic.WithRelated(readErr, rows.Close())
		}
		problems = append(problems, problem)
	}
	if err := rows.Err(); err != nil {
		readErr := databaseIntegrityCheckFailure(path, "read SQLite quick check results", err)
		return diagnostic.WithRelated(readErr, rows.Close())
	}
	if err := rows.Close(); err != nil {
		return databaseIntegrityCheckFailure(path, "close SQLite quick check results", err)
	}
	if len(problems) == 1 && problems[0] == "ok" {
		return nil
	}
	if len(problems) == 0 {
		problems = []string{"SQLite quick check returned no result"}
	}
	return stateDatabaseCorruptionError(path, "check integrity",
		fmt.Errorf("SQLite quick check reported inconsistent database state: %s", strings.Join(problems, "; ")), problems)
}

func databaseIntegrityCheckFailure(path, stage string, cause error) error {
	if isSQLiteCorruption(cause) {
		return stateDatabaseCorruptionError(path, "check integrity", cause, nil)
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "state database integrity could not be checked",
		Fields: []diagnostic.Field{{Label: "state database", Value: path}, {Label: "stage", Value: stage}},
		Hint:   "retry after the current vm operation finishes", Cause: cause,
	}
}

func stateDatabaseCorruptionError(path, operation string, cause error, problems []string) error {
	fields := []diagnostic.Field{{Label: "operation", Value: operation}, {Label: "state database", Value: path}}
	if len(problems) != 0 {
		fields = append(fields, diagnostic.Field{Label: "integrity check", Value: "failed"})
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeCorrupt, Summary: "saved state is corrupt", Fields: fields,
		Hint: "stop vm operations, preserve the database, and restore a verified backup before retrying", Cause: cause,
	}
}

func isSQLiteCorruption(err error) bool {
	type sqliteErrorCoder interface {
		Code() int
	}
	var sqliteError sqliteErrorCoder
	if !errors.As(err, &sqliteError) {
		return false
	}
	code := sqliteError.Code() & 0xff
	return code == sqlite3.SQLITE_CORRUPT || code == sqlite3.SQLITE_NOTADB
}

func initializeSchema(ctx context.Context, db *sql.DB) error {
	return initializeSchemaAt(ctx, db, databaseName, nil)
}

func initializeSchemaAt(ctx context.Context, db *sql.DB, path string, backupMigration schemaMigrationBackup) error {
	var legacy, gooseTable int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&legacy); err != nil {
		return fmt.Errorf("inspect legacy state schema: %w", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'goose_db_version'`).Scan(&gooseTable); err != nil {
		return fmt.Errorf("inspect Goose state schema: %w", err)
	}
	var sourceVersion int64
	hasExistingSchema := legacy != 0 || gooseTable != 0
	if legacy != 0 && gooseTable == 0 {
		if err := db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&sourceVersion); err != nil {
			return fmt.Errorf("read legacy state schema version: %w", err)
		}
		if sourceVersion != 1 {
			return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "legacy state database version is not supported", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "database version", Value: strconv.FormatInt(sourceVersion, 10)}, {Label: "supported legacy version", Value: "1"}}, Hint: "migrate the database with a compatible older vm version first"}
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
	provider, err := stateMigrationProvider(db, migrationFS)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "this vm executable is incomplete", Fields: []diagnostic.Field{{Label: "missing component", Value: "embedded state migrations"}}, Hint: "reinstall or rebuild vm", Cause: err}
	}
	sources := provider.ListSources()
	if len(sources) == 0 {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "this vm executable is incomplete", Fields: []diagnostic.Field{{Label: "missing component", Value: "embedded state migrations"}}, Hint: "reinstall or rebuild vm"}
	}
	targetVersion := sources[len(sources)-1].Version
	if gooseTable != 0 {
		sourceVersion, err = provider.GetDBVersion(ctx)
		if err != nil {
			return fmt.Errorf("read state database migration version: %w", err)
		}
	}
	if sourceVersion > targetVersion {
		return &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "state database schema is newer than this vm version",
			Fields: []diagnostic.Field{
				{Label: "source", Value: path},
				{Label: "database version", Value: strconv.FormatInt(sourceVersion, 10)},
				{Label: "supported version", Value: strconv.FormatInt(targetVersion, 10)},
			},
			Hint: "use a compatible newer vm version or restore the matching pre-migration backup while the daemon is stopped",
		}
	}
	backupPath := ""
	if hasExistingSchema && sourceVersion < targetVersion && backupMigration != nil {
		backupPath, err = backupMigration(sourceVersion, targetVersion)
		if err != nil {
			return err
		}
	}
	if _, err := provider.Up(ctx); err != nil {
		fields := []diagnostic.Field{{Label: "source", Value: path}, {Label: "target version", Value: strconv.FormatInt(targetVersion, 10)}}
		if backupPath != "" {
			fields = append(fields, diagnostic.Field{Label: "migration backup", Value: backupPath})
		}
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "state database migration failed", Fields: fields, Hint: "preserve the database and retry with a compatible vm version", Cause: err}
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

func withImmediate(ctx context.Context, db *sql.DB, fn func(*sql.Conn) error) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return stateUpdateError("open transaction", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			cleanup := stateUpdateError("close transaction", closeErr)
			if err == nil {
				err = cleanup
			} else {
				err = diagnostic.WithRelated(err, cleanup)
			}
		}
	}()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return stateUpdateError("begin transaction", err)
	}
	defer func() {
		if err != nil {
			if _, rollbackErr := conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`); rollbackErr != nil {
				err = diagnostic.WithRelated(err, stateUpdateError("roll back transaction", rollbackErr))
			}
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

func withRead[T any](ctx context.Context, db *sql.DB, fn func(sqlRunner) (T, error)) (result T, err error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, stateReadError("begin transaction", err)
	}
	defer func() {
		if err == nil {
			return
		}
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = readRollbackError(err, rollbackErr)
		}
	}()
	result, err = fn(tx)
	if err != nil {
		err = stateReadError("read records", err)
		return result, err
	}
	if commitErr := tx.Commit(); commitErr != nil {
		err = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "saved state read could not be completed", Fields: []diagnostic.Field{{Label: "operation", Value: "finish read transaction"}, {Label: "reason", Value: normalizedDatabaseReason(commitErr)}}, Hint: databaseRecoveryHint(commitErr), Cause: commitErr}
		return result, err
	}
	return result, nil
}

func readRollbackError(primary, rollback error) error {
	return diagnostic.WithRelated(primary, stateReadError("roll back read transaction", rollback))
}

func stateUpdateError(operation string, cause error) error {
	if diagnostic.Primary(cause) != nil {
		return cause
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "saved state cannot be updated", Fields: []diagnostic.Field{{Label: "operation", Value: operation}, {Label: "reason", Value: normalizedDatabaseReason(cause)}}, Hint: databaseRecoveryHint(cause), Cause: cause}
}

func stateReadError(operation string, cause error) error {
	if diagnostic.Primary(cause) != nil {
		return cause
	}
	if errors.Is(cause, errInvalidStateRow) {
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
		return ""
	}
}

func (s *Store) write(ctx context.Context, description string, fn func(*sql.Conn) error) error {
	db, err := s.database(ctx)
	if err != nil {
		return err
	}
	return action.Do(ctx, description, func() error {
		return s.withDatabaseLock(ctx, db, func(current *sql.DB) error { return withImmediate(ctx, current, fn) })
	})
}

func readStore[T any](ctx context.Context, store *Store, fn func(sqlRunner) (T, error)) (result T, err error) {
	read := func() (T, error) {
		var current T
		db, err := store.database(ctx)
		if err != nil {
			return current, err
		}
		err = store.withDatabaseLock(ctx, db, func(currentDB *sql.DB) error {
			var readErr error
			current, readErr = withRead(ctx, currentDB, fn)
			return readErr
		})
		return current, err
	}
	return readWithCorruptionRecovery(filepath.Join(store.dir, databaseName), read, store.Close)
}

func readWithCorruptionRecovery[T any](databasePath string, read func() (T, error), reset func() error) (result T, err error) {
	result, err = read()
	if err == nil || !isSQLiteCorruption(err) {
		return result, err
	}
	if resetErr := reset(); resetErr != nil {
		return result, diagnostic.WithRelated(
			stateDatabaseCorruptionError(databasePath, "read records", err, nil), resetErr)
	}
	result, err = read()
	if err != nil && isSQLiteCorruption(err) {
		return result, stateDatabaseCorruptionError(databasePath, "read records", err, nil)
	}
	return result, err
}

func (s *Store) withDatabaseLock(ctx context.Context, expected *sql.DB, operation func(*sql.DB) error) (returnErr error) {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	db, err := s.databaseForAccess(ctx, expected)
	if err != nil {
		return err
	}
	if s.lock == nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "state database lock is unavailable", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(s.dir, lockName)}}}
	}
	lockTimeout := s.databaseLockTimeout()
	deadline := time.Now().Add(lockTimeout)
	for {
		err := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state database is busy", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(s.dir, lockName)}, {Label: "configured timeout", Value: lockTimeout.String()}}, Hint: "wait for the other vm operation to finish and retry", Cause: err}
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return statePathError("state database lock wait was canceled", filepath.Join(s.dir, lockName), ctx.Err())
		case <-timer.C:
		}
	}
	defer func() {
		if unlockErr := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN); unlockErr != nil {
			cleanup := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "state database lock cannot be released", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(s.dir, lockName)}}, Cause: unlockErr}
			if returnErr == nil {
				returnErr = cleanup
			} else {
				returnErr = diagnostic.WithRelated(returnErr, cleanup)
			}
		}
	}()
	return operation(db)
}

func (s *Store) databaseForAccess(ctx context.Context, expected *sql.DB) (*sql.DB, error) {
	s.mu.Lock()
	current := s.db
	s.mu.Unlock()
	if current == expected {
		return current, nil
	}
	return s.database(ctx)
}
