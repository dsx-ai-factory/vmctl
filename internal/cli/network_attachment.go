// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/netip"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	vmnetwork "github.com/awrenn/vm/internal/network"
)

func (c *CLI) networkAttach(ctx context.Context, args []string, ip, mac string) int {
	if len(args) != 2 {
		return c.usageFail(requiredInput("network and machine", "vm network attach", "vm network attach [--ip <CIDR>] [--mac <MAC>] <network> <machine>"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	network, err := vmnetwork.Resolve(ctx, c.Store, args[0])
	if err != nil {
		return c.fail(err)
	}
	machine, err := c.Store.Resolve(ctx, args[1])
	if err != nil {
		return c.fail(err)
	}
	normalizedIP := ""
	if ip != "" {
		prefix, parseErr := netip.ParsePrefix(ip)
		if parseErr != nil {
			return c.usageFail(&diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "IP address is invalid",
				Fields: []diagnostic.Field{{Label: "option", Value: "--ip"}, {Label: "received value", Value: ip}, {Label: "expected format", Value: "CIDR notation, such as 10.80.0.12/24"}}, Cause: parseErr,
			})
		}
		normalizedIP = prefix.String()
	}
	normalizedMAC := vmnetwork.MACForAttachment(machine.ID, network.ID)
	if mac != "" {
		normalizedMAC, err = requestedMAC(mac, machine.ID)
		if err != nil {
			return c.usageFail(err)
		}
	}
	operationCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	updated, err := c.machineService().AttachNetwork(operationCtx, machine.ID, domain.MachineNIC{
		NetworkID: network.ID, NetworkName: network.Name, MAC: normalizedMAC, IP: normalizedIP,
	})
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutf("%s\n", updated.ID)
	return 0
}

func (c *CLI) networkDetach(ctx context.Context, args []string, force bool) int {
	if len(args) != 2 {
		return c.usageFail(requiredInput("network and machine", "vm network detach", "vm network detach [--force] <network> <machine>"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	network, err := vmnetwork.Resolve(ctx, c.Store, args[0])
	if err != nil {
		return c.fail(err)
	}
	service := c.machineService()
	restart, err := service.NetworkDetachRequiresRestart(ctx, args[1], network.ID)
	if err != nil {
		return c.fail(err)
	}
	if restart && !force {
		interactive, inspectErr := c.interactive()
		if inspectErr != nil {
			return c.fail(inspectErr)
		}
		if !interactive {
			return c.usageFail(&diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "running guest restart requires confirmation",
				Fields: []diagnostic.Field{{Label: "machine", Value: args[1]}, {Label: "network", Value: network.Name}},
				Hint:   "rerun with '--force' to force-stop and restart the guest non-interactively",
			})
		}
		confirmed, confirmErr := c.confirmGuestRestart(network.Name, args[1])
		if confirmErr != nil {
			return c.fail(confirmErr)
		}
		if !confirmed {
			return c.fail(&diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "network detach was cancelled",
				Fields: []diagnostic.Field{{Label: "machine", Value: args[1]}, {Label: "network", Value: network.Name}},
				Hint:   "no machine or network state was changed",
			})
		}
	}
	operationCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	updated, err := service.DetachNetwork(operationCtx, args[1], network.ID, force)
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutf("%s\n", updated.ID)
	return 0
}

func (c *CLI) confirmGuestRestart(network, machine string) (bool, error) {
	if err := c.writeStderr("Detaching network %s will stop and restart guest %s, discarding its in-memory state. Continue? [y/N]: ", network, machine); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(c.Stdin).ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return false, inputReadError("read guest restart confirmation", err)
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}
