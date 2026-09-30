// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/internal/clients/dpuovs"
)

// Network uses ordinary Linux or OVS bridges. Uplink membership, addressing,
// routes and higher-level policy remain under DPU OS configuration.
type Network struct {
	Kind string
	Run  func(context.Context, string, ...string) error
}

func (n Network) Apply(ctx context.Context, c control.Configuration) error {
	if n.Kind != "linux" && n.Kind != "ovs" && n.Kind != "none" {
		return failure("Unknown device networking backend", nil)
	}
	if n.Kind == "none" {
		return nil
	}
	client := dpuovs.NewLive()
	run := n.Run
	if run == nil {
		run = func(ctx context.Context, command string, args ...string) error {
			if _, err := client.Run(ctx, command, args...); err != nil {
				return failure("Cannot configure device networking", err)
			}
			return nil
		}
	}
	for i := uint16(0); i <= c.Effective.Functions(); i++ {
		bridge, port := bridgeName(i), fmt.Sprintf("mlx5h%d", i)
		if n.Kind == "ovs" {
			if err := run(ctx, "ovs-vsctl", "--timeout=5", "--may-exist", "add-br", bridge, "--", "--may-exist", "add-port", bridge, port); err != nil {
				return err
			}
		} else {
			if n.Run == nil { // Validate an existing bridge before assigning device ports.
				if _, err := os.Stat(filepath.Join("/sys/class/net", bridge)); errors.Is(err, os.ErrNotExist) {
					if err := run(ctx, "ip", "link", "add", bridge, "type", "bridge"); err != nil {
						return err
					}
				} else if err != nil {
					return failure("Cannot inspect device bridge", err)
				}
				data, err := client.Run(ctx, "ip", "-json", "-details", "link", "show", "dev", bridge)
				if err != nil {
					return failure("Cannot inspect device bridge", err)
				}
				var links []struct {
					Info struct {
						Kind string `json:"info_kind"`
					} `json:"linkinfo"`
				}
				if err := json.Unmarshal([]byte(data), &links); err != nil {
					return failure("Cannot decode device bridge", err)
				}
				if len(links) != 1 || links[0].Info.Kind != "bridge" {
					return failure("Device bridge name belongs to another interface", nil)
				}
			}
			if err := run(ctx, "ip", "link", "set", port, "master", bridge); err != nil {
				return err
			}
		}
		if err := run(ctx, "ip", "link", "set", port, "up"); err != nil {
			return err
		}
		if err := run(ctx, "ip", "link", "set", bridge, "up"); err != nil {
			return err
		}
	}
	if n.Kind == "ovs" {
		for i := c.Effective.Functions() + 1; i <= limits.MaxVFs; i++ {
			if err := run(ctx, "ovs-vsctl", "--timeout=5", "--if-exists", "del-port", bridgeName(i), fmt.Sprintf("mlx5h%d", i)); err != nil {
				return err
			}
		}
	}
	return nil
}
