// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// devlink exposes the modeled BlueField ports through the command interface
// consumed by DPF. The dataplane netdevs themselves are real Linux devices.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
)

type port struct {
	Type       string         `json:"type"`
	Netdev     string         `json:"netdev"`
	Flavor     string         `json:"flavour"`
	Port       int            `json:"port"`
	Controller int            `json:"controller,omitempty"`
	PFNumber   int            `json:"pfnum,omitempty"`
	SFNumber   int            `json:"sfnum,omitempty"`
	Function   map[string]any `json:"function,omitempty"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Getenv); err != nil {
		log.Printf("devlink: %v", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer, getenv func(string) string) error {
	if len(args) != 3 || args[0] != "port" || args[1] != "show" || args[2] != "-j" {
		return errors.New("only 'devlink port show -j' is supported by the virtual hardware")
	}
	directory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if directory == "" {
		directory = hardwarestate.DefaultDirectory
	}
	sfs, err := hardwarestate.LoadSFs(directory)
	if err != nil {
		return err
	}
	ports := map[string]port{
		"pci/0000:03:00.0/0": {Type: "eth", Netdev: "p0", Flavor: "physical", Port: 0},
	}
	for _, sf := range sfs {
		ports[sf.Key] = port{
			Type: "eth", Netdev: sf.Netdev, Flavor: "pcisf", Port: 229376 + sf.Number,
			Controller: 0, PFNumber: 0, SFNumber: sf.Number,
			Function: map[string]any{"state": "active", "opstate": "attached", "trust": trustValue(sf.Trusted)},
		}
	}
	if err := json.NewEncoder(output).Encode(map[string]any{"port": ports}); err != nil {
		return fmt.Errorf("encode modeled devlink ports: %w", err)
	}
	return nil
}

func trustValue(trusted bool) string {
	if trusted {
		return "on"
	}
	return "off"
}
