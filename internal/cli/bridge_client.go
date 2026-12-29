// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/NVIDIA/vmctl/internal/clients/qemu"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/equipmentbridge"
	"github.com/NVIDIA/vmctl/internal/reconcile/process"
	"github.com/NVIDIA/vmctl/internal/subprocess"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

// Keep the listener in the foreground client. Only the installed vm paired
// with the daemon opens its state or speaks its command protocol.
func (c *CLI) serveBridgeClient(ctx context.Context, clientPath, socket, device, target string) (returnErr error) {
	// Only the client paired with the daemon can parse that version's
	// project configuration. Require explicit state and pass its path through.
	if c.requestedStateDirectory == "" {
		return requiredInput("--state-dir", "vm machine equipment-bridge", "vm --state-dir <directory> machine equipment-bridge --power-client <path> --socket <path> <machine>")
	}
	directory, err := absoluteStateDirectory(c.requestedStateDirectory)
	if err != nil {
		return err
	}
	vm, err := openBridgeClient(clientPath)
	if err != nil {
		return err
	}
	defer func() {
		if err := vm.Close(); err != nil {
			problem := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge power client could not be closed", Cause: err}
			if returnErr == nil {
				returnErr = problem
			} else {
				returnErr = diagnostic.WithRelated(returnErr, problem)
			}
		}
	}()
	client := &bridgeClient{vm: vm, dir: directory, output: subprocess.Output, observe: qemu.InspectProcess}
	// Local actions bypass the daemon's command deadline. Give this
	// listener the same default lifetime without loading old configuration.
	ctx, cancel := context.WithTimeout(ctx, vmdconfig.Default().ActionTimeout)
	defer cancel()
	return equipmentbridge.ServeWithEvents(ctx, socket, device, target, client, c.Stdout)
}

func openBridgeClient(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "EquipmentBridge requires an absolute power client path"}
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge power client cannot be opened", Cause: err}
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, diagnostic.WithRelated(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "EquipmentBridge power client must be an executable regular file", Fields: []diagnostic.Field{{Label: "client path", Value: path}}, Cause: err}, file.Close())
	}
	return file, nil
}

type bridgeClient struct {
	vm      *os.File
	dir, id string
	output  func(context.Context, subprocess.Spec) ([]byte, error)
	observe func(string) (process.Identity, bool, error)
}

func (b *bridgeClient) call(ctx context.Context, args ...string) ([]byte, error) {
	// Inherit the open executable at fd 3. Replacing the file at the supplied
	// path cannot redirect a later power command to a different executable.
	out, err := b.output(ctx, subprocess.Spec{
		Operation:  "equipment bridge " + args[0],
		Executable: "/proc/self/fd/3", ExtraFiles: []*os.File{b.vm},
		Arguments: append([]string{"--state-dir", b.dir}, args...),
	})
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge power client failed", Fields: []diagnostic.Field{{Label: "operation", Value: args[0]}}, Cause: err, CauseSensitive: true}
	}
	return out, nil
}

// Decode only identity and power information, not unrelated machines' settings.
type bridgeMachine struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	State      domain.MachineState `json:"state"`
	Runtime    *domain.Runtime     `json:"runtime"`
	BootIntent *domain.BootIntent  `json:"boot_intent"`
}

var bridgeMachineID = regexp.MustCompile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

func (b *bridgeClient) Inspect(ctx context.Context, target string) (domain.Machine, error) {
	if target == "" || strings.HasPrefix(target, "-") || b.id != "" && target != b.id {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "EquipmentBridge power client requires an exact machine name or full ID"}
	}
	// Older clients perform an expensive full reconciliation on inspect.
	// ps includes runtime identities. Some newer versions omit stopped VMs.
	data, err := b.call(ctx, "ps", "--format", "json")
	if err != nil {
		return domain.Machine{}, err
	}
	var list struct {
		Machines []bridgeMachine `json:"machines"`
	}
	if err := json.Unmarshal(data, &list); err != nil || list.Machines == nil {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge power client returned an invalid machine list", Cause: err, CauseSensitive: true}
	}
	var selected *bridgeMachine
	for i := range list.Machines {
		candidate := &list.Machines[i]
		if candidate.Name != target && !strings.EqualFold(candidate.ID, target) {
			continue
		}
		if selected != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "EquipmentBridge machine selection is ambiguous"}
		}
		selected = candidate
	}
	if selected == nil {
		data, err = b.call(ctx, "inspect", target)
		if err != nil {
			return domain.Machine{}, err
		}
		selected = &bridgeMachine{}
		if err := json.Unmarshal(data, selected); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge power client returned an invalid machine", Cause: err, CauseSensitive: true}
		}
	}
	m := domain.Machine{ID: selected.ID, Name: selected.Name, State: selected.State, Runtime: selected.Runtime, BootIntent: selected.BootIntent}
	if !bridgeMachineID.MatchString(m.ID) || (m.Name != target && !strings.EqualFold(m.ID, target)) || (b.id != "" && b.id != m.ID) {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "EquipmentBridge power client returned a different machine"}
	}
	if rt := m.Runtime; rt != nil && rt.Phase == domain.RuntimeRunning {
		seen, alive, err := b.observe(rt.PIDFile)
		if err != nil || !alive || !seen.Complete() || seen.PID != rt.PID || seen.StartTime != rt.ProcessStartTime || seen.HostBootID != rt.HostBootID {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge could not verify the running machine", Fields: []diagnostic.Field{{Label: "machine", Value: m.ID}}, Cause: err}
		}
	}
	b.id = m.ID
	return m, nil
}

func (b *bridgeClient) Apply(ctx context.Context, id, action string) error {
	if id == "" || id != b.id {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "EquipmentBridge power command does not match the bound machine"}
	}
	var args []string
	switch action {
	case "On":
		args = []string{"start", id}
	case "ForceOff":
		args = []string{"kill", id}
	case "GracefulShutdown":
		args = []string{"stop", id}
	case "PowerCycle", "ForceRestart":
		args = []string{"restart", "--force", id}
	default:
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "EquipmentBridge power command is unsupported"}
	}
	_, err := b.call(ctx, args...)
	return err
}
