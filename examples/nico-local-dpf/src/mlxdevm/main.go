// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// mlxdevm applies firmware SF function attributes to the backing Linux netdev.
package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
)

func main() {
	if err := run(os.Args[1:], os.Getenv, runCommand); err != nil {
		log.Printf("mlxdevm: %v", err)
		os.Exit(1)
	}
}

type commandRunner func(string, ...string) error

func run(args []string, getenv func(string) string, command commandRunner) error {
	if len(args) != 6 || args[0] != "port" || args[1] != "function" || args[2] != "set" || args[3] == "" || args[4] != "hw_addr" {
		return errors.New("only 'mlxdevm port function set PORT hw_addr MAC' is supported")
	}
	if _, err := net.ParseMAC(args[5]); err != nil {
		return fmt.Errorf("invalid SF MAC address %q: %w", args[5], err)
	}
	directory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if directory == "" {
		directory = hardwarestate.DefaultDirectory
	}
	state, err := hardwarestate.LoadSFs(directory)
	if err != nil {
		return err
	}
	sf, ok := hardwarestate.SFByKey(state, args[3])
	if !ok {
		return fmt.Errorf("modeled SF port %q does not exist", args[3])
	}
	if err := command("ip", "link", "set", "dev", sf.Netdev, "address", args[5]); err != nil {
		return fmt.Errorf("set SF netdev MAC: %w", err)
	}
	return nil
}

func runCommand(name string, args ...string) error {
	command := exec.Command(name, args...) // #nosec G204,G702 -- The caller runs only ip link set with a stored SF name and a parsed MAC, without a shell.
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, output)
	}
	return nil
}
