// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	vmnetwork "github.com/nvidia-dev/vmctl/internal/network"
)

var ErrAttachmentChanged = errors.New("machine network attachments changed during operation")

type attachmentService struct {
	Store       MachineStore
	Runtime     backend.NetworkAttacher
	Networks    vmnetwork.NICManager
	Transitions transitionService
}

func (s attachmentService) DetachRequiresRestart(ctx context.Context, target, networkID string) (bool, error) {
	machine, err := s.prepare(ctx, target)
	if err != nil {
		return false, err
	}
	_, present := attachmentName(machine, networkID)
	return present && machine.State == domain.MachineRunning, nil
}

func (s attachmentService) Attach(ctx context.Context, target string, nic domain.MachineNIC) (domain.Machine, error) {
	return s.attach(ctx, target, "", nic, false)
}

func (s attachmentService) AttachStack(ctx context.Context, target, stack string, nic domain.MachineNIC) (domain.Machine, error) {
	return s.attach(ctx, target, stack, nic, true)
}

func (s attachmentService) attach(ctx context.Context, target, stack string, nic domain.MachineNIC, plannedSlot bool) (domain.Machine, error) {
	var machine domain.Machine
	var err error
	if stack == "" {
		machine, err = s.prepare(ctx, target)
	} else {
		machine, err = s.prepareStack(ctx, target, stack)
	}
	if err != nil {
		return domain.Machine{}, err
	}
	if plannedSlot && machine.State == domain.MachineFrozen {
		return domain.Machine{}, attachmentRace(&machine, "stack reconciliation", nic.NetworkName)
	}
	for _, existing := range machine.NICs {
		if existing.NetworkID == nic.NetworkID || existing.NetworkName == nic.NetworkName {
			return domain.Machine{}, &diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "network is already attached to machine",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: nic.NetworkName}},
				Hint:   "inspect the machine before retrying", Cause: ErrAttachmentChanged,
			}
		}
	}
	if len(machine.NICs) >= machine.MaxNICSlots {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "machine has no available managed NIC slots",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "configured capacity", Value: fmt.Sprint(machine.MaxNICSlots)}, {Label: "attached managed NICs", Value: fmt.Sprint(len(machine.NICs))}},
			Hint:   "recreate the machine with a larger max_nic_slots value",
		}
	}
	nic.AttachmentID = nic.NetworkID
	if nic.AttachmentID == "" {
		nic.AttachmentID = nic.NetworkName
	}
	availableSlot := availableNICSlot(machine.NICs)
	if plannedSlot && nic.Slot != availableSlot {
		return domain.Machine{}, attachmentRace(&machine, "attach", nic.NetworkName)
	}
	nic.Slot = availableSlot
	if machine.State == domain.MachineStopped {
		return s.saveStoppedAttach(ctx, machine, nic)
	}
	if !supportsLiveNetworkAttach(machine) {
		machineType := machine.MachineType
		if machineType == "" {
			machineType = "q35"
		}
		nicModel := machine.NICModel
		if nicModel == "" {
			nicModel = "virtio-net-pci"
		}
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "machine configuration does not support live network attachment",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "architecture", Value: machine.Arch}, {Label: "machine type", Value: machineType}, {Label: "NIC model", Value: nicModel}, {Label: "supported configuration", Value: "x86_64 Q35 with virtio-net-pci"}},
			Hint:   fmt.Sprintf("stop %s, attach the network while it is stopped, then start it", machine.Name),
		}
	}
	if machine.Runtime == nil || machine.Runtime.NetworkTopologyVersion == 0 || machine.Runtime.MaxNICSlots != machine.MaxNICSlots {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "machine runtime does not support live network attachment",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: nic.NetworkName}},
			Hint:   fmt.Sprintf("stop and start %s once before retrying the attachment", machine.Name),
		}
	}
	if s.Runtime == nil || s.Networks == nil {
		return domain.Machine{}, unavailableAttachment(machine, nic.NetworkName)
	}
	prepared, err := s.Networks.PrepareNIC(ctx, machine, nic)
	if err != nil {
		return domain.Machine{}, err
	}
	preparedRuntime := domain.RuntimeNIC{
		AttachmentID: nic.AttachmentID, Slot: nic.Slot, NetworkID: nic.NetworkID,
		Tap: prepared.Tap, NamespacePID: prepared.NamespacePID,
		DeviceID: fmt.Sprintf("nic-device-%d", nic.Slot), NetdevID: fmt.Sprintf("nic-netdev-%d", nic.Slot),
		Phase: domain.RuntimeNICPrepared,
	}
	saved, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if !sameAttachmentSnapshot(*current, machine) {
			return attachmentRace(current, "attach", nic.NetworkName)
		}
		current.NICs = append(current.NICs, nic)
		current.Runtime.NICs = append(current.Runtime.NICs, preparedRuntime)
		return nil
	})
	if err != nil {
		cleanupErr := s.Networks.ReleaseNIC(context.WithoutCancel(ctx), prepared)
		if cleanupErr != nil {
			return domain.Machine{}, &diagnostic.Error{
				Code: diagnostic.CodeInternal, Summary: "network attachment could not be saved and cleanup was incomplete",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: nic.NetworkName}},
				Hint:   "inspect the machine network namespace before retrying", Cause: err, Related: []error{cleanupErr},
			}
		}
		return domain.Machine{}, err
	}
	runtimeNIC, err := s.Runtime.AttachNetwork(ctx, saved, nic, prepared)
	if err != nil {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "network attachment did not complete",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: nic.NetworkName}, {Label: "saved attachment phase", Value: string(domain.RuntimeNICPrepared)}},
			Hint:   fmt.Sprintf("stop and start %s to reconcile the prepared attachment", machine.Name), Cause: err,
		}
	}
	attached, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.Runtime == nil || current.Runtime.BootID != saved.Runtime.BootID {
			return attachmentRace(current, "finish attach", nic.NetworkName)
		}
		for index := range current.Runtime.NICs {
			if current.Runtime.NICs[index].AttachmentID == nic.AttachmentID {
				current.Runtime.NICs[index] = runtimeNIC
				return nil
			}
		}
		return attachmentRace(current, "finish attach", nic.NetworkName)
	})
	if err != nil {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "network was attached but its completed state could not be saved",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: nic.NetworkName}, {Label: "saved attachment phase", Value: string(domain.RuntimeNICPrepared)}, {Label: "observed runtime state", Value: "attached"}},
			Hint:   fmt.Sprintf("stop and start %s before retrying", machine.Name), Cause: err,
		}
	}
	return attached, nil
}

func (s attachmentService) UpdateStack(ctx context.Context, target, stack string, expected, desired []domain.MachineNIC) (domain.Machine, error) {
	machine, err := s.prepareStack(ctx, target, stack)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != domain.MachineStopped {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "stack machine networks can only be replaced while the guest is stopped",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}},
			Hint:   "retry 'vm stack up' so it can reconcile the complete network change",
		}
	}
	if machine.Runtime != nil || !slices.Equal(machine.NICs, expected) {
		return domain.Machine{}, attachmentRace(&machine, "stack reconciliation", stack)
	}
	if err := validatePlannedStackNICs(machine, desired); err != nil {
		return domain.Machine{}, err
	}
	return s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		domain.NormalizeMachineNICs(current)
		if current.Stack != stack || current.State != domain.MachineStopped || current.Runtime != nil ||
			current.MaxNICSlots != machine.MaxNICSlots || !slices.Equal(current.NICs, expected) {
			return attachmentRace(current, "stack reconciliation", stack)
		}
		current.NICs = append([]domain.MachineNIC(nil), desired...)
		return nil
	})
}

func validatePlannedStackNICs(machine domain.Machine, desired []domain.MachineNIC) error {
	if len(desired) > machine.MaxNICSlots {
		return &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "planned stack network change exceeds machine capacity",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "configured capacity", Value: fmt.Sprint(machine.MaxNICSlots)}, {Label: "planned managed NICs", Value: fmt.Sprint(len(desired))}},
		}
	}
	attachments := make(map[string]struct{}, len(desired))
	networks := make(map[string]struct{}, len(desired))
	slots := make(map[int]struct{}, len(desired))
	macs := make(map[string]struct{}, len(desired))
	for _, nic := range desired {
		if nic.AttachmentID == "" || nic.NetworkID == "" || nic.NetworkName == "" || nic.Slot < 0 || nic.Slot >= machine.MaxNICSlots {
			return invalidPlannedStackNIC(machine, nic, "required identity or slot is invalid")
		}
		if _, exists := attachments[nic.AttachmentID]; exists {
			return invalidPlannedStackNIC(machine, nic, "attachment identity is duplicated")
		}
		if _, exists := networks[nic.NetworkID]; exists {
			return invalidPlannedStackNIC(machine, nic, "network is duplicated")
		}
		if _, exists := slots[nic.Slot]; exists {
			return invalidPlannedStackNIC(machine, nic, "slot is duplicated")
		}
		if nic.MAC != "" {
			if _, exists := macs[nic.MAC]; exists {
				return invalidPlannedStackNIC(machine, nic, "MAC address is duplicated")
			}
			macs[nic.MAC] = struct{}{}
		}
		attachments[nic.AttachmentID] = struct{}{}
		networks[nic.NetworkID] = struct{}{}
		slots[nic.Slot] = struct{}{}
	}
	return nil
}

func invalidPlannedStackNIC(machine domain.Machine, nic domain.MachineNIC, problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "planned stack network change is invalid",
		Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: nic.NetworkName}, {Label: "problem", Value: problem}},
	}
}

func (s attachmentService) Detach(ctx context.Context, target, networkID string, force bool) (domain.Machine, error) {
	machine, err := s.prepare(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	networkName, present := attachmentName(machine, networkID)
	if !present {
		return machine, nil
	}
	if machine.State == domain.MachineStopped {
		return s.saveStoppedDetach(ctx, machine, networkID)
	}
	var stopped domain.Machine
	if force {
		change, prepareErr := s.Transitions.prepareKill(ctx, machine.ID)
		if prepareErr != nil {
			return domain.Machine{}, prepareErr
		}
		stopped, err = s.Transitions.execute(ctx, change)
	} else {
		change, prepareErr := s.Transitions.prepareStop(ctx, machine.ID)
		if prepareErr != nil {
			return domain.Machine{}, prepareErr
		}
		stopped, err = s.Transitions.execute(ctx, change)
	}
	if err != nil {
		return domain.Machine{}, err
	}
	updated, err := s.Store.Update(ctx, stopped.ID, func(current *domain.Machine) error {
		if current.State != domain.MachineStopped || !slices.Equal(current.NICs, stopped.NICs) {
			return attachmentRace(current, "detach", networkName)
		}
		removeDesiredNIC(current, networkID)
		return nil
	})
	if err != nil {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "machine stopped but network could not be detached",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: networkName}, {Label: "saved state", Value: string(domain.MachineStopped)}},
			Hint:   fmt.Sprintf("retry 'vm network detach %s %s'", networkName, machine.Name), Cause: err,
		}
	}
	change, err := s.Transitions.prepareStart(ctx, updated.ID)
	if err == nil {
		updated, err = s.Transitions.execute(ctx, change)
	}
	if err != nil {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "network was detached but machine could not be restarted",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: networkName}, {Label: "saved state", Value: string(domain.MachineStopped)}},
			Hint:   fmt.Sprintf("run 'vm start %s'", machine.Name), Cause: err,
		}
	}
	return updated, nil
}

func (s attachmentService) prepare(ctx context.Context, target string) (domain.Machine, error) {
	if s.Store == nil {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine network attachment service is unavailable"}
	}
	machine, err := s.Store.Resolve(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	domain.NormalizeMachineNICs(&machine)
	if machine.Stack != "" {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "stack-managed machine network attachments cannot be changed directly",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "stack", Value: machine.Stack}},
			Hint:   "edit the stack configuration and redeploy it",
		}
	}
	if machine.State == domain.MachineFrozen {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "frozen machine network attachments cannot be changed",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}},
			Hint:   fmt.Sprintf("run 'vm unfreeze %s' first", machine.Name),
		}
	}
	if machine.State != domain.MachineStopped && machine.State != domain.MachineRunning {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "machine has an invalid saved state", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}}}
	}
	return machine, nil
}

func (s attachmentService) prepareStack(ctx context.Context, target, stack string) (domain.Machine, error) {
	if s.Store == nil {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine network attachment service is unavailable"}
	}
	machine, err := s.Store.Resolve(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	domain.NormalizeMachineNICs(&machine)
	if stack == "" || machine.Stack != stack {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "stack machine ownership changed during network reconciliation",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "expected stack", Value: stack}, {Label: "saved stack", Value: machine.Stack}},
			Hint:   "inspect the stack and retry 'vm stack up'", Cause: ErrAttachmentChanged,
		}
	}
	if machine.State != domain.MachineStopped && machine.State != domain.MachineRunning && machine.State != domain.MachineFrozen {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "machine has an invalid saved state", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}}}
	}
	return machine, nil
}

func (s attachmentService) saveStoppedAttach(ctx context.Context, machine domain.Machine, nic domain.MachineNIC) (domain.Machine, error) {
	return s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if !sameAttachmentSnapshot(*current, machine) {
			return attachmentRace(current, "attach", nic.NetworkName)
		}
		current.NICs = append(current.NICs, nic)
		return nil
	})
}

func (s attachmentService) saveStoppedDetach(ctx context.Context, machine domain.Machine, networkID string) (domain.Machine, error) {
	return s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if !sameAttachmentSnapshot(*current, machine) {
			return attachmentRace(current, "detach", networkID)
		}
		removeDesiredNIC(current, networkID)
		return nil
	})
}

func sameAttachmentSnapshot(current, snapshot domain.Machine) bool {
	return current.State == snapshot.State && current.Stack == snapshot.Stack && current.MaxNICSlots == snapshot.MaxNICSlots &&
		slices.Equal(current.NICs, snapshot.NICs) && reflect.DeepEqual(current.Runtime, snapshot.Runtime)
}

func availableNICSlot(nics []domain.MachineNIC) int {
	used := make(map[int]struct{}, len(nics))
	for _, nic := range nics {
		used[nic.Slot] = struct{}{}
	}
	for slot := 0; ; slot++ {
		if _, exists := used[slot]; !exists {
			return slot
		}
	}
}

func attachmentName(machine domain.Machine, networkID string) (string, bool) {
	for _, nic := range machine.NICs {
		if nic.NetworkID == networkID || nic.NetworkName == networkID {
			return nic.NetworkName, true
		}
	}
	if machine.Runtime != nil {
		for _, nic := range machine.Runtime.NICs {
			if nic.NetworkID == networkID {
				return networkID, true
			}
		}
	}
	return "", false
}

func removeDesiredNIC(machine *domain.Machine, networkID string) {
	kept := machine.NICs[:0]
	for _, nic := range machine.NICs {
		if nic.NetworkID != networkID && nic.NetworkName != networkID {
			kept = append(kept, nic)
		}
	}
	machine.NICs = kept
}

func attachmentRace(machine *domain.Machine, operation, network string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "machine network attachments changed during " + operation,
		Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: network}},
		Hint:   "inspect the machine and retry", Cause: ErrAttachmentChanged,
	}
}

func unavailableAttachment(machine domain.Machine, network string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "live network attachment is unavailable",
		Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: network}},
		Hint:   "restart the machine with a QEMU backend that supports live network attachment",
	}
}

func supportsLiveNetworkAttach(machine domain.Machine) bool {
	if machine.Arch != "" && machine.Arch != "x86_64" && machine.Arch != "amd64" {
		return false
	}
	if machine.MachineType != "" && machine.MachineType != "q35" {
		return false
	}
	return machine.NICModel == "" || machine.NICModel == "virtio-net-pci"
}
