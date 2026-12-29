// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	urfavecli "github.com/urfave/cli/v3"
)

// When a host still runs an earlier daemon, only its matching client should
// open the daemon connection. Keep this option local and out of RPC dispatch.
func (c *CLI) equipmentBridgeCommand() *urfavecli.Command {
	cmd := commandLeaf("equipment-bridge", "serve InfraSim power requests for one machine", "<machine>", func(ctx context.Context, cmd *urfavecli.Command) int {
		return c.equipmentBridge(ctx, cmd.Args().Slice(), cmd.String("socket"), cmd.String("device"), cmd.String("power-client"))
	}, fileOption("socket", "", "absolute Unix socket path in a private directory"),
		stringOption("device", "dpu0", "EquipmentBridge device name"),
		fileOption("power-client", "", "use the installed vm client for an older host daemon and write JSON events to stdout"))
	action := cmd.Action
	cmd.Action = func(ctx context.Context, command *urfavecli.Command) error {
		if command.IsSet("power-client") {
			if command.String("power-client") == "" {
				return &commandExit{code: 2, cause: requiredInput("--power-client", "vm machine equipment-bridge", "vm machine equipment-bridge --power-client <path> --socket <path> <machine>")}
			}
			return c.localAction(action)(ctx, command)
		}
		return c.passToDaemon(action)(ctx, command)
	}
	return cmd
}

func (c *CLI) equipmentBridge(ctx context.Context, args []string, socket, device, client string) int {
	const command = "vm machine equipment-bridge"
	const usage = command + " --socket <path> [--device <name>] <machine>"
	if len(args) != 1 {
		return c.usageFail(requiredInput("machine", command, usage))
	}
	if socket == "" {
		return c.usageFail(requiredInput("--socket", command, usage))
	}
	if client != "" {
		if err := c.serveBridgeClient(ctx, client, socket, device, args[0]); err != nil {
			return c.fail(err)
		}
		return 0
	}
	if err := c.machineApplicationService().ServeEquipmentBridge(ctx, args[0], socket, device); err != nil {
		return c.fail(err)
	}
	return 0
}
