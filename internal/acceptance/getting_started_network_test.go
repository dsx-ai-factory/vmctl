// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestGettingStartedGatewayUsesStableLabInterfaceIdentity(t *testing.T) {
	const labMAC = "02:00:00:78:00:01"
	root := filepath.Join("..", "..")
	stackPath := filepath.Join(root, "examples", "getting-started", "stack.yaml")
	for _, path := range []string{
		stackPath,
		filepath.Join(root, "internal", "cli", "testdata", "getting-started", "stack.yaml"),
	} {
		config, err := vmstack.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		gateway := config.VMs["network"]
		if len(gateway.NICs) != 1 || gateway.NICs[0].MAC != labMAC {
			t.Fatalf("getting-started gateway NICs in %s = %#v, want lab MAC %s", path, gateway.NICs, labMAC)
		}
	}

	guidePath := filepath.Join(root, "GETTING_STARTED.md")
	guide, err := os.ReadFile(guidePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(guide), `mac: "`+labMAC+`"`) {
		t.Fatalf("%s missing gateway lab MAC %s", guidePath, labMAC)
	}

	imagePath := filepath.Join(root, "examples", "getting-started", "network", "Image.pkr.hcl")
	image, err := os.ReadFile(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`macaddress: "` + labMAC + `"`,
		"set-name: lab0",
		"interface=lab0",
		"ip saddr 10.78.0.0/24 masquerade",
		"systemctl is-active --quiet dnsmasq nftables",
		`test \"$(sysctl -n net.ipv4.ip_forward)\" = 1`,
		"ip -4 -o address show dev lab0",
		"ip -4 route show default",
	} {
		if !strings.Contains(string(image), want) {
			t.Fatalf("getting-started gateway image missing %q", want)
		}
	}
	for _, device := range []string{"enp0s3", "enp1s0", "ens3"} {
		if strings.Contains(string(image), device) {
			t.Fatalf("getting-started gateway image still depends on PCI-derived interface name %s", device)
		}
	}
}
