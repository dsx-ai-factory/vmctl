// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// mlnx-sf models BlueField SF creation while backing every SF with a real
// Linux netdev that the example dataplane can attach to Open vSwitch.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Getenv, runCommand); err != nil {
		log.Printf("mlnx-sf: %v", err)
		os.Exit(1)
	}
}

type commandRunner func(string, ...string) error

func run(args []string, output io.Writer, getenv func(string) string, command commandRunner) error {
	directory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if directory == "" {
		directory = hardwarestate.DefaultDirectory
	}
	if len(args) == 3 && args[0] == "-a" && args[1] == "show" && args[2] == "-j" {
		return show(directory, output)
	}
	number, device, trusted, err := parseCreate(args)
	if err != nil {
		return err
	}
	state, err := hardwarestate.LoadSFs(directory)
	if err != nil {
		return err
	}
	if _, exists := hardwarestate.SFByNumber(state, number); exists {
		return nil
	}
	netdev := fmt.Sprintf("pf0sf%d", number)
	if err := command("ip", "link", "add", "name", netdev, "type", "dummy"); err != nil {
		return fmt.Errorf("create SF netdev %s: %w", netdev, err)
	}
	if err := command("ip", "link", "set", "dev", netdev, "up"); err != nil {
		return fmt.Errorf("activate SF netdev %s: %w", netdev, err)
	}
	key := fmt.Sprintf("pci/%s/%d", device, 229376+number)
	auxiliary := fmt.Sprintf("mlx5_core.sf.%d", number)
	if err := createAuxiliaryFiles(getenv, auxiliary); err != nil {
		return err
	}
	state = append(state, hardwarestate.SF{
		Key: key, Netdev: netdev, AuxDev: auxiliary, Device: device, Number: number, Trusted: trusted,
	})
	sort.Slice(state, func(left, right int) bool { return state[left].Number < state[right].Number })
	return hardwarestate.SaveSFs(directory, state)
}

func parseCreate(args []string) (int, string, bool, error) {
	if len(args) != 6 && len(args) != 7 {
		return 0, "", false, errors.New("unsupported virtual SF operation")
	}
	if args[0] != "--action" || args[1] != "create" || args[2] != "--device" || args[3] == "" || args[4] != "--sfnum" {
		return 0, "", false, errors.New("unsupported virtual SF operation")
	}
	number, err := strconv.Atoi(args[5])
	if err != nil || number < 0 || number > 110 {
		return 0, "", false, fmt.Errorf("invalid SF number %q", args[5])
	}
	trusted := len(args) == 7 && args[6] == "-t"
	if len(args) == 7 && !trusted {
		return 0, "", false, errors.New("unsupported virtual SF option")
	}
	return number, args[3], trusted, nil
}

func show(directory string, output io.Writer) error {
	state, err := hardwarestate.LoadSFs(directory)
	if err != nil {
		return err
	}
	response := make(map[string]any, len(state))
	for _, sf := range state {
		response[sf.Key] = map[string]any{
			"type": "eth", "netdev": sf.Netdev, "flavour": "pcisf",
			"controller": 0, "pfnum": 0, "sfnum": sf.Number,
			"splittable": false,
			"function":   map[string]any{"state": "active", "opstate": "attached", "trust": trustValue(sf.Trusted)},
			"device":     sf.Device, "sfindex": sf.Key, "aux_dev": sf.AuxDev,
			"sf_netdev": sf.Netdev, "rdma_dev": "mlx5_0",
		}
	}
	if err := json.NewEncoder(output).Encode(response); err != nil {
		return fmt.Errorf("encode modeled SF inventory: %w", err)
	}
	return nil
}

func createAuxiliaryFiles(getenv func(string) string, auxiliary string) error {
	root := getenv("NICO_LOCAL_HARDWARE_SYSFS_ROOT")
	if root == "" {
		root = "/run/nico-local-hardware-sysfs"
	}
	deviceDriver := filepath.Join(root, "auxiliary", "devices", auxiliary, "driver")
	if err := os.MkdirAll(deviceDriver, 0o755); err != nil {
		return fmt.Errorf("create modeled auxiliary device: %w", err)
	}
	if err := os.WriteFile(filepath.Join(deviceDriver, "unbind"), nil, 0o644); err != nil {
		return fmt.Errorf("create modeled auxiliary unbind control: %w", err)
	}
	return nil
}

func runCommand(name string, args ...string) error {
	command := exec.Command(name, args...)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, output)
	}
	return nil
}

func trustValue(trusted bool) string {
	if trusted {
		return "on"
	}
	return "off"
}
