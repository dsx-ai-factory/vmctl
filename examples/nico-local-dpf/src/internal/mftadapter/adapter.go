// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package mftadapter supplies the lab board operations outside the mlx5 model.
// Supported NIC settings always go through vendor MFT into the device; this
// package never keeps a second copy of firmware configuration or privilege mode.
package mftadapter

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/model"
	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/mlx5pci"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

type backend struct {
	resolve       func(string) (string, error)
	vendor        func(string, []string) ([]byte, error)
	configuration func() (control.Configuration, error)
}

// These values describe the fixed software board used by this example. The
// SF count matches the native device capacity; the OS creates that SF pool.
// In particular PF_NUM_PF_MSIX does not resize the device's MSI-X table.
var boardProfile = map[string]string{
	"PF_BAR2_ENABLE": "0", "PER_PF_NUM_SF": "1", "PF_TOTAL_SF": strconv.Itoa(model.MaxSFs),
	"PF_SF_BAR_SIZE": "10", "NUM_PF_MSIX_VALID": "0",
	"PF_NUM_PF_MSIX_VALID": "1", "PF_NUM_PF_MSIX": "228",
	"INTERNAL_CPU_OFFLOAD_ENGINE": "0", "LAG_RESOURCE_ALLOCATION": "1",
	"HIDE_PORT2_PF": "True", "NUM_OF_PF": "1", "LINK_TYPE_P1": "ETH", "LINK_TYPE_P2": "ETH",
}

var deviceDefaults = []string{"INTERNAL_CPU_MODEL=1", "SRIOV_EN=1", "NUM_OF_VFS=2"}

func run(tool string, args []string, out io.Writer, b backend) error {
	args = append([]string(nil), args...)
	// Even literal MST globs (NPD runs nsenter after shell expansion) must reach
	// the native PCI config file, never the inventory-only alias file.
	for i := 0; i < len(args); i++ {
		if args[i] == "-d" || args[i] == "--device" {
			if i+1 == len(args) {
				return invalid("MFT device argument is missing")
			}
			device, err := b.resolve(args[i+1])
			if err != nil {
				return err
			}
			args[i+1] = device
			i++
		}
	}
	switch tool {
	case "mlxconfig":
		translated, err := configArgs(args)
		if err != nil {
			return err
		}
		args = translated
		if args == nil {
			return nil
		}
	case "mlxprivhost":
		args = privilegeArgs(args)
	case "mlxfwreset":
		if len(args) == 4 && args[0] == "-d" && args[2] == "s" && args[3] == "--json" {
			config, err := b.configuration()
			if err != nil {
				return err
			}
			return writeResetStatus(out, config)
		}
		for _, arg := range args {
			if arg == "reset" || arg == "r" {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "NIC reset requires a host power cycle",
					Hint: "power-cycle the attached host through the lab BMC to activate saved mlx5 settings"}
			}
		}
	default:
		return invalid("Unknown lab MFT adapter")
	}
	result, err := b.vendor(tool, args)
	if err != nil {
		return err
	}
	if _, err := out.Write(result); err != nil {
		return unavailable("Cannot write MFT output", err)
	}
	return nil
}

func configArgs(args []string) ([]string, error) {
	for i, arg := range args {
		if arg == "reset" {
			if i != len(args)-1 {
				return nil, invalid("Unexpected arguments after NVConfig reset")
			}
			// Reset only the implemented NV settings to their actual device defaults.
			// The immutable software board profile has no persisted settings to clear.
			result := append([]string(nil), args[:i]...)
			result = append(result, "set")
			return append(result, deviceDefaults...), nil
		}
		if arg != "set" {
			continue
		}
		var result []string
		withDefault := false
		for _, option := range args[:i] {
			if option == "--with_default" {
				withDefault = true
			} else {
				result = append(result, option)
			}
		}
		result = append(result, "set")
		prefix := len(result)
		supplied := make(map[string]bool)
		for _, assignment := range args[i+1:] {
			name, value, ok := strings.Cut(assignment, "=")
			if expected, board := boardProfile[name]; board {
				if !ok || value != expected {
					return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Unsupported lab board profile setting",
						Fields: []diagnostic.Field{{Label: "requested setting", Value: assignment}, {Label: "supported setting", Value: name + "=" + expected}}}
				}
				continue
			}
			// Unknown fields remain vendor errors, never a catch-all successful shim.
			result = append(result, assignment)
			supplied[name] = true
		}
		if withDefault {
			// MFT's full-device default enumeration is not modeled. Expand only
			// our supported settings, preserving explicit values and vendor writes.
			for _, assignment := range deviceDefaults {
				name, _, _ := strings.Cut(assignment, "=")
				if !supplied[name] {
					result = append(result, assignment)
				}
			}
		}
		if len(result) == prefix && len(args) > i+1 {
			return nil, nil
		}
		return result, nil
	}
	return args, nil
}

func privilegeArgs(args []string) []string {
	restricted := false
	for _, arg := range args {
		if arg == "r" || arg == "restrict" {
			restricted = true
		}
	}
	if !restricted {
		return args
	}
	result := make([]string, 0, len(args))
	for _, arg := range args {
		switch arg {
		case "--disable_rshim", "--disable_tracer", "--disable_counter_rd", "--disable_port_owner":
			// This lab has none of these host-facing management surfaces. Restricting
			// them requires no extra hardware action. The actual host write permission
			// is still changed by vendor mlxprivhost, in the shared device authority.
		default:
			result = append(result, arg)
		}
	}
	return result
}

func writeResetStatus(out io.Writer, c control.Configuration) error {
	pending := []string{}
	if c.Saved.SRIOV != c.Effective.SRIOV {
		pending = append(pending, "SRIOV_EN")
	}
	if c.Saved.VFs != c.Effective.VFs {
		pending = append(pending, "NUM_OF_VFS")
	}
	reasons := []string{}
	if len(pending) > 0 {
		reasons = append(reasons, "host power cycle required to activate saved mlx5 settings")
	}
	status := struct {
		Needed  bool     `json:"reset_needed"`
		Pending []string `json:"pending_nvconfig_parameters"`
		Reasons []string `json:"reasons"`
	}{len(pending) > 0, pending, reasons}
	if err := json.NewEncoder(out).Encode(status); err != nil {
		return unavailable("Cannot write NIC reset status", err)
	}
	return nil
}

func invalid(summary string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary}
}
func unavailable(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}

func resolveDevice(device, root string) (string, error) {
	native, err := mlx5pci.Find(root)
	if err != nil {
		return "", err
	}
	if device == native || device == strings.TrimPrefix(native, "0000:") || device == "/dev/mst/mt41692_pciconf0" || device == "/dev/mst/mt*_pciconf0" {
		return native, nil
	}
	return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "MFT device is not the attached mlx5 client",
		Fields: []diagnostic.Field{{Label: "requested device", Value: device}, {Label: "attached device", Value: native}}}
}
