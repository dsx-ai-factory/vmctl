// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stackbundle

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/logging"
)

// KVM defaults to host. Both host and max expose host-dependent features.
// Ignore model options when deciding whether to compare CPU identities.
func hostCPUModel(model string) bool {
	name, _, _ := strings.Cut(model, ",")
	return model == "" || name == "host" || name == "max"
}

func (s Service) readHostCPU() (string, error) {
	if s.hostCPUReader != nil {
		return s.hostCPUReader()
	}
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "", failure("Cannot read host CPU identity", err)
	}
	return cpuIdentity(string(data))
}

// Compare the set of CPU models, independent of core count and enumeration
// order. ARM64 reports MIDR components instead of a marketing name.
func cpuIdentity(info string) (string, error) {
	var models []string
	for _, block := range strings.Split(info, "\n\n") {
		fields := map[string]string{}
		for line := range strings.SplitSeq(block, "\n") {
			key, value, ok := strings.Cut(line, ":")
			if ok {
				fields[strings.TrimSpace(key)] = strings.Join(strings.Fields(value), " ")
			}
		}
		if fields["processor"] == "" {
			continue
		}
		keys := []string{"vendor_id", "cpu family", "model", "stepping", "model name"}
		if fields["CPU implementer"] != "" {
			keys = []string{"CPU implementer", "CPU part", "CPU variant", "CPU revision"}
		}
		var parts []string
		for _, key := range keys {
			if fields[key] == "" {
				return "", &diagnostic.Error{
					Code:    diagnostic.CodeUnavailable,
					Summary: "Cannot identify host CPU",
					Fields:  []diagnostic.Field{{Label: "missing CPU field", Value: key}},
				}
			}
			parts = append(parts, key+" "+fields[key])
		}
		models = append(models, strings.Join(parts, ", "))
	}
	if len(models) == 0 {
		return "", failure("No processor found in /proc/cpuinfo", nil)
	}
	slices.Sort(models)
	return strings.Join(slices.Compact(models), "; "), nil
}

func checkHostCPUs(ctx context.Context, b Bundle, read func() (string, error)) error {
	var current string
	for _, m := range b.Machines {
		// For auto, the recorded identity itself signals a host-dependent KVM guest.
		// Preserve the requested accelerator policy for restore and restart.
		if !hostCPUModel(m.Spec.CPUModel) || m.Accelerator == "tcg" || (m.Accelerator != "kvm" && m.HostCPU == "") {
			continue
		}
		if m.HostCPU == "" {
			logging.Warn(ctx, "Snapshot has no host CPU identity; skipping CPU comparison", "machine", m.Spec.Name)
			continue
		}
		if current == "" {
			var err error
			current, err = read()
			if err != nil {
				return err
			}
		}
		if current != m.HostCPU {
			return &diagnostic.Error{
				Code:    diagnostic.CodeConflict,
				Summary: "Snapshot restore failed: host CPU mismatch",
				Fields: []diagnostic.Field{
					{Label: "Expected CPU", Value: m.HostCPU},
					{Label: "Current CPU", Value: current},
				},
				Hint: "Restoring host-passthrough snapshots requires a matching CPU.",
			}
		}
	}
	return nil
}
