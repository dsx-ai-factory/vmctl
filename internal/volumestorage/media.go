// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package volumestorage describes managed volume files. Immutable media
// metadata stays outside the payload directory so interrupted deletion retains
// the owner until the volume catalog has committed removal.
package volumestorage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"golang.org/x/sys/unix"
)

const MetadataFile = "media.json"

type metadata struct {
	Version   int                       `json:"version"`
	Target    string                    `json:"target"`
	Selection domain.MediaBootSelection `json:"selection"`
}

func Path(directory, id string) (string, error) {
	if !filepath.IsAbs(directory) || id == "" || id == "." || id == ".." || filepath.Base(id) != id || strings.ContainsAny(id, "\\\x00") {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "volume storage identity is invalid"}
	}
	return filepath.Join(directory, "volumes", id, "media", "disk.raw"), nil
}

// HasMetadata is a structural marker in the existing volumes.path column.
// A missing manifest must never turn managed media into a writable data volume.
func HasMetadata(path string) bool {
	return filepath.Base(path) == "disk.raw" && filepath.Base(filepath.Dir(path)) == "media" &&
		filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))) == "volumes"
}

func metadataPath(v domain.Volume) (string, error) {
	root := filepath.Dir(filepath.Dir(v.Path))
	expected, err := Path(filepath.Dir(filepath.Dir(root)), v.ID)
	if err != nil {
		return "", err
	}
	if expected != v.Path {
		return "", invalid(v, "managed media path does not match its volume identity", nil)
	}
	return filepath.Join(root, MetadataFile), nil
}

func invalid(v domain.Volume, problem string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "managed media metadata is invalid", Fields: []diagnostic.Field{{Label: "volume", Value: v.ID}, {Label: "problem", Value: problem}}, Cause: cause}
}

func unavailable(v domain.Volume, problem string, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: "managed media metadata cannot be accessed", Fields: []diagnostic.Field{{Label: "volume", Value: v.ID}, {Label: "problem", Value: problem}}, Cause: cause}
}

func validate(v domain.Volume, m metadata) error {
	if m.Version != 1 || m.Target == "" || m.Selection.MediaID != v.ID || m.Selection.SizeBytes != v.SizeBytes {
		return invalid(v, "saved identity, target or size does not match the volume", nil)
	}
	if err := bootselection.ValidateMediaSelection(m.Selection); err != nil {
		return invalid(v, "saved media selection is incomplete", err)
	}
	return nil
}

// Read fails closed on missing, corrupt, oversized or substituted metadata.
func Read(v domain.Volume) (domain.Volume, error) {
	path, err := metadataPath(v)
	if err != nil {
		return v, err
	}
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0) // #nosec G304 -- exact managed volume path, never guest input
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ELOOP) {
			return v, invalid(v, "metadata file is missing or unsafe", err)
		}
		return v, unavailable(v, "metadata file cannot be opened", err)
	}
	info, statErr := file.Stat()
	if statErr != nil {
		return v, unavailable(v, "metadata file cannot be inspected", errors.Join(statErr, file.Close()))
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 16384 {
		return v, invalid(v, "metadata must be a private regular file of at most 16384 bytes", file.Close())
	}
	payload, readErr := io.ReadAll(io.LimitReader(file, 16385))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return v, unavailable(v, "metadata file cannot be read", err)
	}
	if len(payload) > 16384 {
		return v, invalid(v, "metadata exceeds 16384 bytes", nil)
	}
	var m metadata
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return v, invalid(v, "metadata is not valid JSON", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return v, invalid(v, "metadata contains trailing content", err)
	}
	if err := validate(v, m); err != nil {
		return v, err
	}
	if v.Type == domain.VolumeTypeMedia && (v.OwnerBMCMachineID != m.Selection.BMCID || v.OwnerTargetID != m.Target || v.ContentSHA256 != m.Selection.SHA256) {
		return v, invalid(v, "database ownership conflicts with the metadata", nil)
	}
	v.Type, v.OwnerTargetID = domain.VolumeTypeMedia, m.Target
	v.OwnerBMCMachineID, v.OwnerDevice, v.ContentSHA256 = m.Selection.BMCID, m.Selection.OwnerDevice, m.Selection.SHA256
	return v, nil
}

// Write precedes catalog insertion while the state lock is held. If the process
// stops before committing the row, reconciliation can discard this metadata;
// payload upload cannot begin until catalog insertion has returned successfully.
func Write(v domain.Volume) (returnErr error) {
	m := metadata{Version: 1, Target: v.OwnerTargetID, Selection: v.BootSelection()}
	if err := validate(v, m); err != nil {
		return err
	}
	path, err := metadataPath(v)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return invalid(v, "metadata cannot be encoded", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return unavailable(v, "metadata directory cannot be created", err)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".media-*")
	if err != nil {
		return unavailable(v, "metadata cannot be staged", err)
	}
	defer func() {
		if err := os.Remove(file.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			returnErr = errors.Join(returnErr, unavailable(v, "temporary metadata cannot be removed", err))
		}
	}()
	_, writeErr := file.Write(payload)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return unavailable(v, "metadata cannot be persisted", err)
	}
	// Link gives no-replace publication. A retry may use exactly the same owner.
	if err := os.Link(file.Name(), path); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return unavailable(v, "metadata cannot be published", err)
		}
		existing, readErr := Read(domain.Volume{ID: v.ID, Path: v.Path, SizeBytes: v.SizeBytes})
		if readErr != nil {
			return readErr
		}
		want, encodeErr := json.Marshal(m)
		got, existingErr := json.Marshal(metadata{Version: 1, Target: existing.OwnerTargetID, Selection: existing.BootSelection()})
		if err := errors.Join(encodeErr, existingErr); err != nil {
			return invalid(v, "metadata cannot be compared", err)
		}
		if !bytes.Equal(want, got) {
			return invalid(v, "existing metadata belongs to another upload", nil)
		}
	}
	for _, dir := range []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path)), filepath.Dir(filepath.Dir(filepath.Dir(path)))} {
		if err := syncDir(dir); err != nil {
			return unavailable(v, "metadata directory cannot be persisted", err)
		}
	}
	return nil
}

func syncDir(path string) error {
	f, err := os.Open(path) // #nosec G304 -- managed storage directory
	if err != nil {
		return fmt.Errorf("open metadata directory: %w", err)
	}
	return errors.Join(f.Sync(), f.Close())
}

// SyncPayloadParent persists the newly created payload directory before the
// catalog can mark its contents ready. The importer syncs the file and its own
// directory first; this sync covers that directory's entry in the volume root.
func SyncPayloadParent(v domain.Volume) error {
	if HasMetadata(v.Path) {
		if err := syncDir(filepath.Dir(filepath.Dir(v.Path))); err != nil {
			return unavailable(v, "payload directory cannot be persisted", err)
		}
	}
	return nil
}

// RemovePayload retains the manifest and makes payload removal durable before
// the caller deletes the catalog row. Ordinary volumes retain their layout.
func RemovePayload(v domain.Volume) error {
	if err := os.RemoveAll(filepath.Dir(v.Path)); err != nil {
		return unavailable(v, "payload cannot be removed", err)
	}
	if HasMetadata(v.Path) {
		if err := syncDir(filepath.Dir(filepath.Dir(v.Path))); err != nil {
			return unavailable(v, "payload removal cannot be persisted", err)
		}
	}
	return nil
}
