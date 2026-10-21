// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package deviceboot owns bounded boot media uploaded by an authenticated
// device. It never executes, mounts or interprets uploaded filesystem contents.
package deviceboot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
)

type Store interface {
	Dir() string
	ListDeviceBootMedia(context.Context) ([]domain.DeviceBootMedia, error)
	AddDeviceBootMedia(context.Context, domain.DeviceBootMedia) error
	CompleteDeviceBootMedia(context.Context, domain.DeviceBootMedia) error
	ValidateDeviceBootMedia(context.Context, string, domain.DeviceBootSelection) error
	RemoveDeviceBootMedia(context.Context, string, string) error
	TryClaimMachineOperation(context.Context, string) (func() error, bool, error)
}
type Service struct{ Store Store }

func NewService(store Store) Service { return Service{Store: store} }
func failure(summary string, cause error, fields ...diagnostic.Field) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: fields, Cause: cause}
}

func Path(directory, id string) (string, error) {
	if !filepath.IsAbs(directory) || id == "" || id == "." || id == ".." || filepath.Base(id) != id || strings.ContainsAny(id, "\\\x00") {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device boot media storage identity is invalid"}
	}
	return filepath.Join(directory, "device-boot", id, "media.raw"), nil
}

// Import runs under the target operation claim. Its caller must first prove
// the target is off, authorize this exact owner and remove its previous media.
// The ready record is published only after exact length, hash and fsync checks.
func (s Service) Import(ctx context.Context, owner domain.DeviceBootMedia, source io.Reader) (selection domain.DeviceBootSelection, returnErr error) {
	id, err := identifier.New()
	if err != nil {
		return selection, failure("device boot media identity cannot be created", err)
	}
	owner.ID, owner.Phase = id, "creating"
	if source == nil {
		return selection, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device boot media source is missing"}
	}
	if err := bootselection.ValidateDeviceMedia(owner.DeviceBootSelection); err != nil {
		return selection, err
	}
	path, err := Path(s.Store.Dir(), id)
	if err != nil {
		return selection, err
	}
	if err := s.Store.AddDeviceBootMedia(ctx, owner); err != nil {
		return selection, err
	}
	defer func() {
		if returnErr != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			returnErr = errors.Join(returnErr, s.remove(cleanup, owner))
		}
	}()
	if err := os.MkdirAll(filepath.Dir(filepath.Dir(path)), 0700); err != nil {
		return selection, failure("device boot media directory cannot be created", err)
	}
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		return selection, failure("device boot media storage cannot be reserved", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600) // #nosec G304 -- Path confines the generated media ID to the private state store; O_EXCL reserves a new file.
	if err != nil {
		return selection, failure("device boot media cannot be opened", err)
	}
	closed := false
	defer func() {
		if !closed {
			returnErr = errors.Join(returnErr, file.Close())
		}
	}()
	hash := sha256.New()
	buffer := make([]byte, 32<<10)
	var copied int64
	for copied < owner.SizeBytes {
		if err := ctx.Err(); err != nil {
			return selection, err
		}
		n, err := io.ReadFull(source, buffer[:min(int64(len(buffer)), owner.SizeBytes-copied)])
		if n > 0 {
			if _, writeErr := io.MultiWriter(file, hash).Write(buffer[:n]); writeErr != nil {
				return selection, failure("device boot media cannot be written", writeErr)
			}
			copied += int64(n)
		}
		if err != nil {
			return selection, failure("device boot media upload was truncated", err, diagnostic.Field{Label: "expected bytes", Value: fmt.Sprint(owner.SizeBytes)}, diagnostic.Field{Label: "received bytes", Value: fmt.Sprint(copied)})
		}
	}
	// EOF is the caller's explicit commit marker, not merely a byte count.
	var extra [1]byte
	if n, err := source.Read(extra[:]); n != 0 || err != io.EOF {
		if err == nil {
			err = errors.New("extra upload data or missing commit marker")
		}
		return selection, failure("device boot media upload did not end at its declared size", err)
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != owner.SHA256 {
		return selection, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device boot media checksum does not match", Fields: []diagnostic.Field{{Label: "expected SHA-256", Value: owner.SHA256}, {Label: "received SHA-256", Value: actual}}}
	}
	if err := file.Sync(); err != nil {
		return selection, failure("device boot media cannot be synchronized", err)
	}
	closed = true
	if err := file.Close(); err != nil {
		return selection, failure("device boot media cannot be closed", err)
	}
	if err := syncDirectory(filepath.Dir(path)); err != nil {
		return selection, err
	}
	if err := syncDirectory(filepath.Dir(filepath.Dir(path))); err != nil {
		return selection, err
	}
	if err := ctx.Err(); err != nil {
		return selection, err
	}
	if err := s.Store.CompleteDeviceBootMedia(ctx, owner); err != nil {
		return selection, err
	}
	return owner.DeviceBootSelection, nil
}
func syncDirectory(path string) (returnErr error) {
	dir, err := os.Open(path) // #nosec G304 -- Callers supply only parent directories of media paths validated by Path within the private state store.
	if err != nil {
		return failure("device boot media directory cannot be opened", err)
	}
	defer func() { returnErr = errors.Join(returnErr, dir.Close()) }()
	if err := dir.Sync(); err != nil {
		return failure("device boot media directory cannot be synchronized", err)
	}
	return nil
}

func (s Service) Validate(ctx context.Context, target string, selection domain.DeviceBootSelection) (returnErr error) {
	if err := bootselection.ValidateDeviceMedia(selection); err != nil {
		return err
	}
	if err := s.Store.ValidateDeviceBootMedia(ctx, target, selection); err != nil {
		return err
	}
	path, err := Path(s.Store.Dir(), selection.ID)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return failure("selected device boot media cannot be inspected", err)
	}
	if !info.Mode().IsRegular() || info.Size() != selection.SizeBytes || info.Mode().Perm()&0077 != 0 {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "selected device boot media storage changed"}
	}
	file, err := os.Open(path) // #nosec G304 -- Path confines the authorized media ID to the private state store; Lstat above requires an owner-only regular file.
	if err != nil {
		return failure("selected device boot media cannot be opened", err)
	}
	defer func() { returnErr = errors.Join(returnErr, file.Close()) }()
	hash := sha256.New()
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := file.Read(buf)
		if n > 0 {
			if _, e := hash.Write(buf[:n]); e != nil {
				return failure("selected device boot media cannot be hashed", e)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return failure("selected device boot media cannot be read", err)
		}
	}
	if hex.EncodeToString(hash.Sum(nil)) != selection.SHA256 {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "selected device boot media checksum changed"}
	}
	return nil
}
func (s Service) remove(ctx context.Context, m domain.DeviceBootMedia) error {
	path, err := Path(s.Store.Dir(), m.ID)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Dir(path)); err != nil {
		return failure("device boot media storage cannot be removed", err)
	}
	return s.Store.RemoveDeviceBootMedia(ctx, m.ID, m.TargetID)
}

// DestroyOwnedByMachine runs only after the caller stopped the target and holds
// its operation claim. Restrictive database references prevent orphaned storage.
func (s Service) DestroyOwnedByMachine(ctx context.Context, target string) error {
	media, err := s.Store.ListDeviceBootMedia(ctx)
	if err != nil {
		return err
	}
	for _, m := range media {
		if m.TargetID == target {
			if err := s.remove(ctx, m); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s Service) Reconcile(ctx context.Context) error {
	media, err := s.Store.ListDeviceBootMedia(ctx)
	if err != nil {
		return err
	}
	for _, m := range media {
		if m.Phase == "ready" {
			continue
		}
		release, acquired, err := s.Store.TryClaimMachineOperation(ctx, m.TargetID)
		if err != nil {
			return err
		}
		if !acquired {
			continue
		}
		err = func() (returnErr error) {
			defer func() { returnErr = errors.Join(returnErr, release()) }()
			current, err := s.Store.ListDeviceBootMedia(ctx)
			if err != nil {
				return err
			}
			for _, saved := range current {
				if saved.ID == m.ID && saved.Phase == "creating" {
					return s.remove(ctx, saved)
				}
			}
			return nil
		}()
		if err != nil {
			return err
		}
	}
	return nil
}
