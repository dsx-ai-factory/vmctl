// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"context"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

const bootSelectionProtocolVersion = 1

// bootSelectionStatus reports intent, never firmware's currently running boot
// device. Only the media ID is exposed to the BMC, not host paths or owner IDs.
type bootSelectionStatus struct {
	Device  string `json:"boot_device"`
	MediaID string `json:"media_id,omitempty"`
}

type bootAttemptStatus struct {
	MediaID string `json:"media_id"`
	State   string `json:"state"`
}

type bootSelectionResponse struct {
	Pending  bootSelectionStatus  `json:"pending"`
	Reserved *bootSelectionStatus `json:"reserved,omitempty"`
	Attempt  *bootAttemptStatus   `json:"attempt,omitempty"`
}

type bootSelectionBroker interface {
	BootSelection(context.Context, uint32) (bootSelectionResponse, error)
	SetBootMedia(context.Context, uint32, string) (bootSelectionResponse, error)
}

func selectionStatus(network bool, media *domain.MediaBootSelection) bootSelectionStatus {
	if media != nil {
		return bootSelectionStatus{Device: "media", MediaID: media.MediaID}
	}
	if network {
		return bootSelectionStatus{Device: "network"}
	}
	return bootSelectionStatus{Device: "disk"}
}

func machineBootSelection(machine domain.Machine) bootSelectionResponse {
	result := bootSelectionResponse{Pending: selectionStatus(machine.PendingBootOnceNetwork, machine.PendingMediaBoot)}
	if machine.Restart != nil {
		reserved := selectionStatus(machine.Restart.BootOnceNetwork, machine.Restart.MediaBoot)
		result.Reserved = &reserved
	}
	if machine.MediaBootAttempt != nil {
		result.Attempt = &bootAttemptStatus{MediaID: machine.MediaBootAttempt.Selection.MediaID, State: machine.MediaBootAttempt.State}
	}
	return result
}

func (b *PowerBroker) BootSelection(ctx context.Context, peerCID uint32) (bootSelectionResponse, error) {
	return b.withBootSelection(ctx, peerCID, func(_ context.Context, _ *state.Store, _ domain.PowerBinding, target domain.Machine) (bootSelectionResponse, error) {
		return machineBootSelection(target), nil
	})
}

func (b *PowerBroker) SetBootMedia(ctx context.Context, peerCID uint32, mediaID string) (bootSelectionResponse, error) {
	if strings.TrimSpace(mediaID) == "" {
		return bootSelectionResponse{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC media boot request requires a media ID"}
	}
	return b.withBootSelection(ctx, peerCID, func(ctx context.Context, store *state.Store, binding domain.PowerBinding, target domain.Machine) (bootSelectionResponse, error) {
		// Resolve the exact ID through this pair's catalog. Names, prefixes,
		// guest slot serials, and host paths are intentionally not accepted.
		volumes, err := store.ListMediaVolumes(ctx, binding.BMCMachineID, binding.TargetMachineID)
		if err != nil {
			return bootSelectionResponse{}, err
		}
		var selected *domain.MediaBootSelection
		for _, volume := range volumes {
			if volume.ID == mediaID && volume.Phase == domain.VolumeReady && volume.AttachedMachineID == target.ID {
				selected = &domain.MediaBootSelection{MediaID: volume.ID, SHA256: volume.ContentSHA256, BMCID: binding.BMCMachineID}
				break
			}
		}
		if selected == nil {
			return bootSelectionResponse{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput,
				Summary: "BMC boot media is not inserted for this target",
				Hint:    "list and insert an owned media ID before selecting it for boot"}
		}
		if err := bootselection.ValidateMedia(target, *selected); err != nil {
			return bootSelectionResponse{}, err
		}
		saved, err := store.Update(ctx, target.ID, func(current *domain.Machine) error {
			if err := bootselection.ValidateMedia(*current, *selected); err != nil {
				return err
			}
			if current.PendingBootOnceNetwork || current.PendingMediaBoot != nil && *current.PendingMediaBoot != *selected {
				return conflictingBootSelection()
			}
			if current.State == domain.MachineStopped && current.Runtime != nil {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "BMC boot selection cannot change during target launch",
					Hint: "wait for the launch to finish or use BMC ForceOff before retrying"}
			}
			current.PendingMediaBoot = selected
			return nil
		})
		if err != nil {
			return bootSelectionResponse{}, err
		}
		return machineBootSelection(saved), nil
	})
}

func conflictingBootSelection() error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "another BMC boot selection is pending",
		Hint: "send set_boot_device with disk to cancel the pending selection before replacing it"}
}

func (b *PowerBroker) withBootSelection(ctx context.Context, peerCID uint32, operation func(context.Context, *state.Store, domain.PowerBinding, domain.Machine) (bootSelectionResponse, error)) (result bootSelectionResponse, returnErr error) {
	resolved, _, err := b.resolve(ctx, peerCID)
	if err != nil {
		return result, err
	}
	operationCtx, cancel := context.WithTimeout(ctx, resolved.Config.PowerRequestTimeout)
	defer cancel()
	defer func() {
		returnErr = powerOperationTimeout(ctx, operationCtx, resolved.Config.PowerRequestTimeout, returnErr)
	}()
	release, err := b.acquireTarget(operationCtx, resolved.Binding.TargetMachineID)
	if err != nil {
		return result, err
	}
	defer release()
	return withBoundTarget(operationCtx, b.OpenStore, resolved, func(store *state.Store, target domain.Machine) (bootSelectionResponse, error) {
		return operation(operationCtx, store, resolved.Binding, target)
	})
}
