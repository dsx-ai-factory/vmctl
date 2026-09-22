// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/model"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

// The device owns TAP lifetime. This adapter connects each active function to
// its DPF intercept bridge. DPF owns bridge patches, br-sfc and service chains;
// HBN owns tenant addressing and routing. The DPU client stays OS-controlled.
type network struct {
	run func(context.Context, string, ...string) error
}

func intercept(function uint16) (string, string) {
	if function == 0 {
		return "br-vpc", "phost"
	}
	return fmt.Sprintf("br-vf%d", function-1), fmt.Sprintf("pvf%d", function-1)
}

func (n network) apply(ctx context.Context, c control.Configuration) error {
	for fn := uint16(0); fn <= model.MaxVFs; fn++ {
		bridge, patch := intercept(fn)
		port := fmt.Sprintf("mlx5h%d", fn)
		if fn > c.Effective.Functions() {
			if err := n.run(ctx, "ovs-vsctl", "--timeout=5", "--if-exists", "del-port", bridge, port); err != nil {
				return err
			}
			continue
		}
		if err := n.run(ctx, "ovs-vsctl", "--timeout=5", "--may-exist", "add-br", bridge,
			"--", "set", "bridge", bridge, "datapath_type=netdev", "fail_mode=standalone",
			"--", "br-set-external-id", bridge, "bridge-uplink", patch,
			"--", "--may-exist", "add-port", bridge, port,
			"--", "set", "interface", port, "type=system", "mtu_request=1500"); err != nil {
			return err
		}
		for _, name := range []string{port, bridge} {
			if err := n.run(ctx, "ip", "link", "set", "dev", name, "mtu", "1500", "up"); err != nil {
				return err
			}
		}
	}
	return nil
}

func failure(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}

func runCommand(ctx context.Context, name string, args ...string) error {
	_, err := subprocess.Output(ctx, subprocess.Spec{
		Operation: "connect mlx5 to DPF", Executable: name, Arguments: args, CaptureOutput: true,
	})
	if err != nil {
		return failure("Cannot connect mlx5 function to DPF", err)
	}
	return nil
}
