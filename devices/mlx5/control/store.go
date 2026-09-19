// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	_ "modernc.org/sqlite"
)

// Store owns nonvolatile device mode. No client reset path owns or removes it.
// SQLite serializes writers, checks generation and permission in the same
// statement, and makes a mode change durable before returning success.
type Store struct{ db *sql.DB }

func stateError(summary, path string, cause error) error {
	fields := []diagnostic.Field(nil)
	if path != "" {
		fields = append(fields, diagnostic.Field{Label: "state file", Value: path})
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: fields, Cause: cause}
}

func connect(path string) (*Store, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, stateError("Cannot resolve device state file", path, err)
	}
	u := url.URL{Scheme: "file", Path: absolute}
	q := url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(5000)", "synchronous(FULL)"}}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, stateError("Cannot open device state", path, err)
	}
	db.SetMaxOpenConns(1)
	return &Store{db: db}, nil
}

// Initialize explicitly creates a new device's state. Existing state is never
// overwritten, including incomplete or corrupt state from an interrupted init.
func Initialize(ctx context.Context, path string, mode Mode) (returnErr error) {
	if !mode.Valid() {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Device initialization requires trusted-host or zero-trust mode"}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600) // #nosec G304 -- Explicit administrator-selected state file; exclusive creation never replaces existing data.
	if err != nil {
		return stateError("Cannot create device state", path, err)
	}
	if err := f.Close(); err != nil {
		return stateError("Cannot close new device state file", path, err)
	}
	s, err := connect(path)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, s.Close()) }()
	_, err = s.db.ExecContext(ctx, `BEGIN IMMEDIATE;
CREATE TABLE firmware_state (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 version INTEGER NOT NULL CHECK (version = 1),
 mode INTEGER NOT NULL CHECK (mode IN (1, 2)),
 generation INTEGER NOT NULL CHECK (generation > 0)
);
INSERT INTO firmware_state VALUES (1, 1, ?, 1);
COMMIT;`, mode)
	if err != nil {
		return stateError("Cannot initialize device state", path, err)
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return stateError("Cannot open device state directory", path, err)
	}
	if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
		return stateError("Cannot persist device state directory", path, err)
	}
	return nil
}

// Open never initializes missing or corrupt firmware state implicitly.
func Open(ctx context.Context, path string) (*Store, error) {
	s, err := connect(path)
	if err != nil {
		return nil, err
	}
	if _, err := s.Query(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return stateError("Cannot close device state", "", err)
	}
	return nil
}

func (s *Store) Query(ctx context.Context) (Snapshot, error) {
	var result Snapshot
	var version int
	if err := s.db.QueryRowContext(ctx, "SELECT version, mode, generation FROM firmware_state WHERE id = 1").Scan(&version, &result.Mode, &result.Generation); err != nil {
		return Snapshot{}, stateError("Cannot read device state", "", err)
	}
	if version != 1 || !result.Mode.Valid() || result.Generation == 0 || result.Generation >= 1<<63 {
		return Snapshot{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "Device firmware state is invalid"}
	}
	return result, nil
}

// Handle receives a role from the trusted attachment boundary. It must never
// be chosen from a CLI option or guest-controlled request field. Denied, stale,
// and malformed commands are protocol results. Storage failures are terminal
// errors for the owning backend, so a failed write cannot become an ACK.
func (s *Store) Handle(ctx context.Context, role Role, request Request) (Response, error) {
	response := Response{Operation: request.Operation, ID: request.ID, Status: Invalid}
	encoded := request.Encode()
	if _, valid := DecodeRequest(encoded[:]); !valid || (role != Host && role != DPU) {
		return response, nil
	}
	if request.Operation == QueryMode {
		state, err := s.Query(ctx)
		response.Status, response.Snapshot = OK, state
		return response, err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE firmware_state
SET mode = ?, generation = generation + 1
WHERE id = 1 AND version = 1 AND generation = ? AND (mode = ? OR ? = ?)`, request.Mode, request.Generation, TrustedHost, role, DPU)
	if err != nil {
		return Response{}, stateError("Cannot update device mode", "", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return Response{}, stateError("Cannot inspect device mode update", "", err)
	}
	if count == 1 {
		response.Status, response.Mode, response.Generation = OK, request.Mode, request.Generation+1
		return response, nil
	}
	state, err := s.Query(ctx)
	if err != nil {
		return Response{}, err
	}
	response.Snapshot, response.Status = state, Conflict
	if role == Host && state.Mode == ZeroTrust {
		response.Status = Denied
	}
	return response, nil
}
