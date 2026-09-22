// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestDevicePCIAddressRoundTrip(t *testing.T) {
	const input = `version: "0.5"
name: pci-placement
devices:
  nic:
    image: nvcr.io/0494871591892252/devtech-core/test-nic:latest
vms:
  dpu:
    image: base
    devices:
      nic-client:
        source: nic
        port: client
        pci_address: "0000:03:00.0"
`
	for _, address := range []string{"0000:03:00.0", ""} {
		data := strings.ReplaceAll(input, "0000:03:00.0", address)
		config, err := decode("/work/vm.yaml", []byte(data))
		if err != nil {
			t.Fatal(err)
		}
		if config.VMs["dpu"].Devices["nic-client"].PCIAddress != address {
			t.Fatal("address lost during decode")
		}
		normalized, err := Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		if address == "" && strings.Contains(string(normalized), "pci_address") {
			t.Fatalf("automatic address not omitted: %s", normalized)
		}
		again, err := decode("/work/vm.yaml", normalized)
		if err != nil {
			t.Fatal(err)
		}
		if again.VMs["dpu"].Devices["nic-client"].PCIAddress != address {
			t.Fatal("address lost during normalization")
		}
	}
	for _, value := range []string{"null", "123", "true", "[]", "{}", `"0000:03:00.1"`} {
		data := strings.ReplaceAll(input, `"0000:03:00.0"`, value)
		if _, err := decode("/work/vm.yaml", []byte(data)); err == nil {
			t.Fatalf("accepted %s", value)
		}
	}
	data := input + "      second: {source: nic, port: server, pci_address: \"0000:03:00.0\"}\n"
	if _, err := decode("/work/vm.yaml", []byte(data)); err == nil || !strings.Contains(err.Error(), "native PCI address is assigned more than once") {
		t.Fatalf("duplicate address: %v", err)
	}
}

func TestPCIAddressChangesAttachmentIdentity(t *testing.T) {
	a := []domain.DeviceAttachment{{Name: "nic", PCIAddress: "0000:03:00.0"}}
	b := []domain.DeviceAttachment{{Name: "nic", PCIAddress: "0000:04:00.0"}}
	if sameDeviceAttachments(a, b) {
		t.Fatal("address change ignored")
	}
	if !sameDeviceAttachments(a, a) {
		t.Fatal("unchanged address differs")
	}
}
