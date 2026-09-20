// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
)

func TestRunReportsPhysicalAndScalableFunctionPorts(t *testing.T) {
	directory := t.TempDir()
	if err := hardwarestate.SaveSFs(directory, []hardwarestate.SF{{
		Key: "pci/0000:03:00.0/229383", Netdev: "pf0sf7", AuxDev: "mlx5_core.sf.7",
		Device: "0000:03:00.0", Number: 7,
	}}); err != nil {
		t.Fatalf("SaveSFs() error = %v", err)
	}
	var output bytes.Buffer
	if err := run([]string{"port", "show", "-j"}, &output, func(string) string { return directory }); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	var response struct {
		Ports map[string]port `json:"port"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if response.Ports["pci/0000:03:00.0/0"].Netdev != "p0" {
		t.Fatalf("physical port = %#v", response.Ports["pci/0000:03:00.0/0"])
	}
	if response.Ports["pci/0000:03:00.0/229383"].Netdev != "pf0sf7" {
		t.Fatalf("SF port = %#v", response.Ports["pci/0000:03:00.0/229383"])
	}
}
