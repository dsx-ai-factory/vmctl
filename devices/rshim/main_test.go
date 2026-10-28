// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

func TestDiscoveryDescriptor(t *testing.T) {
	var data bytes.Buffer
	if err := native.WriteDescriptor(&data); err != nil {
		t.Fatal(err)
	}
	var got device.Descriptor
	if err := json.Unmarshal(data.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := device.Descriptor{ABI: 2, Name: "rshim", Filesystem: true, Ports: map[string]device.PCIInterface{
		"chip": {Chip: true, PowerControl: true, ConsoleControl: true},
		"host": {PCI: device.PCIIdentity{VendorID: 0x15b3, DeviceID: 0xc2d4, ClassID: 0x0801}, BARs: []uint64{8 << 20}, NoINTx: true, Events: true, Network: true, DMA: true, PCIVendorBytes: 32},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("descriptor = %s", data.Bytes())
	}
}
