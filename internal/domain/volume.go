// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

type VolumeType string

const (
	VolumeTypeData  VolumeType = "data"
	VolumeTypeMedia VolumeType = "media"
)

type VolumePhase string

const (
	VolumeCreating VolumePhase = "creating"
	VolumeReady    VolumePhase = "ready"
	VolumeDeleting VolumePhase = "deleting"
)

// Volume is a durable, unformatted raw block image. Stack ownership controls
// lifecycle only; partitioning, formatting, and mounting belong to the guest.
type Volume struct {
	ID                  string      `json:"id"`
	Name                string      `json:"name"`
	Type                VolumeType  `json:"type"`
	Path                string      `json:"path"`
	SizeBytes           int64       `json:"size_bytes"`
	Phase               VolumePhase `json:"phase"`
	Stack               string      `json:"stack,omitempty"`
	ContentSHA256       string      `json:"content_sha256,omitempty"`
	OwnerBMCMachineID   string      `json:"owner_bmc_machine_id,omitempty"`
	OwnerBMCMachineName string      `json:"owner_bmc_machine_name,omitempty"`
	OwnerTargetID       string      `json:"owner_target_machine_id,omitempty"`
	OwnerTargetName     string      `json:"owner_target_machine_name,omitempty"`
	AttachedMachineID   string      `json:"attached_machine_id,omitempty"`
	AttachedMachineName string      `json:"attached_machine_name,omitempty"`
	CreatedAt           time.Time   `json:"created_at"`
}

// VolumeAttachment records one machine's durable block-device intent.
type VolumeAttachment struct {
	VolumeID      string     `json:"volume_id"`
	Name          string     `json:"name"`
	Type          VolumeType `json:"type"`
	Path          string     `json:"path"`
	ReadOnly      bool       `json:"read_only,omitempty"`
	OwnerBMCID    string     `json:"owner_bmc_machine_id,omitempty"`
	OwnerTargetID string     `json:"owner_target_machine_id,omitempty"`
	ContentSHA256 string     `json:"content_sha256,omitempty"`
}

// VolumeSerial returns the stable 20-byte virtio-blk serial derived from a
// volume UUID. Linux exposes it beneath /dev/disk/by-id/virtio-<serial>.
func VolumeSerial(id string) string {
	serial := strings.ReplaceAll(strings.ToLower(id), "-", "")
	if len(serial) > 20 {
		serial = serial[:20]
	}
	return serial
}

// MediaVolumeSerial is stable across media replacement for one BMC/target
// relationship, so a guest can use one device identity for its virtual-media
// slot without learning host paths or individual volume UUIDs.
func MediaVolumeSerial(bmcMachineID, targetMachineID string) string {
	digest := sha256.Sum256([]byte(bmcMachineID + "\x00" + targetMachineID))
	return hex.EncodeToString(digest[:])[:20]
}
