// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/app"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func (c *CLI) networkAttach(ctx context.Context, args []string, ip, mac string) int {
	if len(args) != 2 {
		return c.usageFail(requiredInput("network and machine", "vm network attach", "vm network attach [--ip <CIDR>] [--mac <MAC>] <network> <machine>"))
	}
	service := c.machineApplicationService()
	if service.AttachNetwork == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine network attach capability is unavailable"})
	}
	response, err := service.AttachNetwork(ctx, app.AttachMachineNetworkRequest{Network: args[0], Target: args[1], IP: ip, MAC: mac})
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutf("%s\n", response.Machine.ID)
	return 0
}

func (c *CLI) networkDetach(ctx context.Context, args []string, force bool) int {
	if len(args) != 2 {
		return c.usageFail(requiredInput("network and machine", "vm network detach", "vm network detach [--force] <network> <machine>"))
	}
	service := c.machineApplicationService()
	if service.CheckDetachNetwork == nil || service.DetachNetwork == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine network detach capability is unavailable"})
	}
	check, err := service.CheckDetachNetwork(ctx, app.CheckMachineNetworkDetachRequest{Network: args[0], Target: args[1]})
	if err != nil {
		return c.fail(err)
	}
	if check.RequiresRestart && !force {
		interactive, inspectErr := c.interactive()
		if inspectErr != nil {
			return c.fail(inspectErr)
		}
		if !interactive {
			return c.usageFail(&diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "running guest restart requires confirmation",
				Fields: []diagnostic.Field{{Label: "machine", Value: args[1]}, {Label: "network", Value: check.Network.Name}},
				Hint:   "rerun with '--force' to force-stop and restart the guest non-interactively",
			})
		}
		confirmed, confirmErr := c.confirmGuestRestart(ctx, check.Network.Name, args[1])
		if confirmErr != nil {
			return c.fail(confirmErr)
		}
		if !confirmed {
			return c.fail(&diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "network detach was cancelled",
				Fields: []diagnostic.Field{{Label: "machine", Value: args[1]}, {Label: "network", Value: check.Network.Name}},
				Hint:   "no machine or network state was changed",
			})
		}
	}
	response, err := service.DetachNetwork(ctx, app.DetachMachineNetworkRequest{Network: args[0], Target: args[1], Force: force})
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutf("%s\n", response.Machine.ID)
	return 0
}

func (c *CLI) confirmGuestRestart(ctx context.Context, network, machine string) (bool, error) {
	if err := c.writeStderr("Detaching network %s will stop and restart guest %s, discarding its in-memory state. Continue? [y/N]: ", network, machine); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(contextConsoleInput(ctx, c.Stdin)).ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return false, inputReadError("read guest restart confirmation", err)
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}
