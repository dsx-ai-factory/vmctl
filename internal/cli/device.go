// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	urfavecli "github.com/urfave/cli/v3"
)

func (c *CLI) deviceCommand() *urfavecli.Command {
	return &urfavecli.Command{Name: "device", Usage: "inspect native devices and authorize peer bindings", OnUsageError: frameworkUsageError, Commands: []*urfavecli.Command{
		leaf("list", "list declared virtual devices", "", c.deviceList),
		leaf("inspect", "inspect a device declaration and its bindings", "<stack/device>", c.deviceInspect),
		{Name: "pair", Usage: "pair native device endpoints across hosts", OnUsageError: frameworkUsageError, Commands: []*urfavecli.Command{
			commandLeaf("offer", "offer an unattached device port", "<stack/device:port>", func(ctx context.Context, cmd *urfavecli.Command) int {
				return c.devicePair(ctx, "offer", cmd.Args().Slice(), cmd.String("listen"), cmd.String("advertise"))
			}, stringOption("listen", "", "local IP:port for the native endpoint"), stringOption("advertise", "", "IP:port reachable from the other host")),
			leaf("accept", "authorize an offer before attachment", "<stack/device:port> <offer-token>", func(ctx context.Context, args []string) int { return c.devicePair(ctx, "accept", args, "", "") }),
			leaf("complete", "authorize the selected responding endpoint", "<stack/device:port> <response-token>", func(ctx context.Context, args []string) int { return c.devicePair(ctx, "complete", args, "", "") }),
			leaf("cancel", "cancel a pending offer", "<stack/device:port>", func(ctx context.Context, args []string) int { return c.devicePair(ctx, "cancel", args, "", "") }),
		}},
	}}
}

func (c *CLI) deviceList(ctx context.Context, args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm device list", args, "vm device list"))
	}
	if c.application.Devices == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device management is unavailable"})
	}
	devices, err := c.application.Devices.List(ctx)
	if err != nil {
		return c.fail(err)
	}
	return c.deviceJSON(devices)
}

func (c *CLI) deviceInspect(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("device", "vm device inspect", "vm device inspect <stack/device>"))
	}
	if c.application.Devices == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device management is unavailable"})
	}
	device, err := c.application.Devices.Resolve(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	return c.deviceJSON(device)
}

func (c *CLI) deviceJSON(value any) int {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "device output cannot be encoded", Cause: err})
	}
	if err := c.writeStdout("%s\n", data); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) devicePair(ctx context.Context, operation string, args []string, listen, advertise string) int {
	count := 2
	if operation == "offer" || operation == "cancel" {
		count = 1
	}
	if len(args) != count {
		return c.usageFail(requiredInput("device pairing arguments", "vm device pair "+operation, "vm device pair "+operation+" <stack/device:port> [token]"))
	}
	s := c.application.Devices
	if s == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device management is unavailable"})
	}
	var result string
	var err error
	switch operation {
	case "offer":
		result, err = s.Offer(ctx, args[0], listen, advertise)
	case "accept":
		result, err = s.Accept(ctx, args[0], args[1])
	case "complete":
		err = s.Complete(ctx, args[0], args[1])
	case "cancel":
		err = s.Cancel(ctx, args[0])
	}
	if err != nil {
		return c.fail(err)
	}
	if result != "" {
		if err := c.writeStdout("%s\n", result); err != nil {
			return c.fail(err)
		}
	}
	return 0
}
