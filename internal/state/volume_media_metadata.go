// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/volumestorage"
)

// PruneMediaMetadata closes the two crash windows around catalog publication:
// metadata persisted before INSERT, and metadata remaining after DELETE. The
// state lock prevents racing publication. Only metadata-only directories can be
// pruned; an uncatalogued payload is diagnosed instead of deleting unknown data.
func (s *Store) PruneMediaMetadata(ctx context.Context) error {
	return s.write(ctx, "clean unused media metadata", func(conn *sql.Conn) error {
		root := filepath.Join(s.Dir(), "volumes")
		entries, err := os.ReadDir(root)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return statePathError("volume directory cannot be inspected", root, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			var exists bool
			if err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM volumes WHERE id=?)`, entry.Name()).Scan(&exists); err != nil {
				return err
			}
			if exists {
				continue
			}
			directory := filepath.Join(root, entry.Name())
			files, err := os.ReadDir(directory)
			if err != nil {
				return statePathError("volume directory cannot be inspected", directory, err)
			}
			managed, metadataOnly := len(files) == 0, true
			for _, file := range files {
				metadata := file.Name() == volumestorage.MetadataFile || strings.HasPrefix(file.Name(), ".media-")
				managed = managed || metadata
				metadataOnly = metadataOnly && metadata && file.Type().IsRegular()
			}
			if !managed {
				continue
			}
			if !metadataOnly {
				return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "uncatalogued media contains unexpected files", Fields: []diagnostic.Field{{Label: "volume directory", Value: directory}}, Hint: "inspect and preserve these files before retrying cleanup"}
			}
			if err := os.RemoveAll(directory); err != nil {
				return statePathError("unused media metadata cannot be removed", directory, err)
			}
			if err := syncDirectory(root); err != nil {
				return statePathError("media cleanup cannot be persisted", root, err)
			}
		}
		return nil
	})
}

func rejectOwnedDeviceMedia(ctx context.Context, r sqlRunner, machine, device string) error {
	volumes, err := listVolumes(ctx, r)
	if err != nil {
		return err
	}
	for _, v := range volumes {
		if v.OwnerDevice != nil && (machine != "" && v.OwnerTargetID == machine || device != "" && v.OwnerDevice.DeviceID == device) {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device media must be removed before its owner", Fields: []diagnostic.Field{{Label: "volume", Value: v.ID}, {Label: "target machine", Value: v.OwnerTargetID}, {Label: "device", Value: v.OwnerDevice.DeviceID}}, Hint: "finish target machine cleanup before removing its saved state"}
		}
	}
	return nil
}
