// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package vmd

import (
	"context"
	"errors"
	"io"
	"strconv"

	"github.com/NVIDIA/vmctl/internal/devicefs"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/pkg/device"
	"github.com/NVIDIA/vmctl/pkg/device/firmware"
)

// Firmware uses the existing authenticated BMC binding. Neither a filesystem
// path nor a target machine/device identifier is accepted from the guest.
func (b *MediaBroker) Firmware(ctx context.Context, cid uint32, operation string, manifest *firmware.Manifest, digest string, payload io.Reader) (firmware.Snapshot, error) {
	if b == nil || b.Power == nil {
		return firmware.Snapshot{}, firmwareFailure("broker is unavailable")
	}
	resolved, _, err := b.Power.resolve(ctx, cid)
	if err != nil {
		return firmware.Snapshot{}, err
	}
	release, err := b.Power.acquireTarget(ctx, resolved.Binding.TargetMachineID)
	if err != nil {
		return firmware.Snapshot{}, err
	}
	defer release()
	return withBoundTarget(ctx, b.Power.OpenStore, resolved, func(store *state.Store, target domain.Machine) (snapshot firmware.Snapshot, result error) {
		devices, err := store.ListDevices(ctx)
		if err != nil {
			return snapshot, err
		}
		board, err := boundFirmwareBoard(devices, target.ID)
		if err != nil {
			return snapshot, err
		}
		path, err := devicefs.Path(store.Dir(), board.ID)
		if err != nil {
			return snapshot, err
		}
		owner, err := devicefs.Open(path)
		if err != nil {
			return snapshot, err
		}
		defer func() { result = errors.Join(result, owner.Close()) }()
		grant, err := owner.FS()
		if err != nil {
			return snapshot, err
		}
		locked, ok := grant.(device.LockedFileSystem)
		if !ok {
			return snapshot, firmwareFailure("filesystem does not support transaction locking")
		}
		flash := firmware.Store{FS: locked, PSID: board.Parameters["firmware_psid"]}
		switch operation {
		case "firmware-state":
			return flash.Read(ctx, false)
		case "firmware-stage":
			if manifest == nil || payload == nil {
				return snapshot, firmwareFailure("stage requires manifest and payload")
			}
			return flash.Stage(ctx, *manifest, payload)
		case "firmware-activate":
			// withBoundTarget holds the lifecycle claim through activation, so
			// a concurrent start cannot invalidate this persisted-state check.
			if target.State != domain.MachineStopped || target.Runtime != nil || target.BootIntent != nil {
				return snapshot, &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "BMC firmware activation requires a fully stopped target",
					Fields: []diagnostic.Field{
						{Label: "board", Value: board.ID},
						{Label: "target machine", Value: target.ID},
						{Label: "state", Value: string(target.State)},
						{Label: "runtime present", Value: strconv.FormatBool(target.Runtime != nil)},
						{Label: "boot intent present", Value: strconv.FormatBool(target.BootIntent != nil)},
					},
					Hint: "stop the bound DPU target and wait for cleanup to finish before activating firmware",
				}
			}
			return flash.Activate(ctx, digest)
		default:
			return snapshot, firmwareFailure("operation is unsupported")
		}
	})
}

// The currently supported board adapter is BF4. Its DPU ports share one flash
// store with the host ports. CX9 attachments are separate NICs, not the board's
// BMC firmware authority. Reject ambiguity rather than selecting by list order
// or PSID (all NICs in a lab may legitimately have the same PSID).
func boundFirmwareBoard(devices []domain.VirtualDevice, machineID string) (domain.VirtualDevice, error) {
	var selected domain.VirtualDevice
	for _, board := range devices {
		if board.Descriptor.Name != "bf4" || !board.Descriptor.Filesystem || board.Parameters["firmware_psid"] == "" {
			continue
		}
		for _, port := range board.Ports {
			if port.MachineID != machineID || (port.Name != "dpu" && port.Name != "dpu-b") {
				continue
			}
			if selected.ID != "" && selected.ID != board.ID {
				return domain.VirtualDevice{}, firmwareFailure("bound machine has multiple BF4 firmware authorities")
			}
			selected = board
		}
	}
	if selected.ID == "" {
		return selected, firmwareFailure("bound machine has no BF4 firmware authority")
	}
	return selected, nil
}

func firmwareFailure(reason string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC firmware " + reason}
}
