// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net"
	"testing"
)

func testConfig(t *testing.T) relayConfig {
	t.Helper()
	environment := map[string]string{
		"NICO_LOCAL_RELAY_CLIENT_INTERFACES": "admin,oob",
		"NICO_LOCAL_RELAY_ADMIN_IP":          "192.168.49.1", "NICO_LOCAL_RELAY_BMC_IP": "192.168.50.1",
		"NICO_LOCAL_PXE_ADMIN_TFTP_IP": "192.168.49.231", "NICO_LOCAL_PXE_BMC_TFTP_IP": "192.168.50.231",
		"NICO_LOCAL_PXE_BMC_BOOT_URL": "http://192.168.50.201:8080/scout.efi", "NICO_LOCAL_HOST_ARCH": "x86_64",
		"NICO_LOCAL_DHCP_SERVER": "127.0.0.1:67",
	}
	cfg, err := configFromEnvironment(func(name string) string { return environment[name] })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRelayKeepsAdminAndOOBRequestsOnTheirDeclaredLinks(t *testing.T) {
	cfg := testConfig(t)
	state := relayState{serverIDs: map[[4]byte][]byte{}, metadata: map[string]map[byte][]byte{}}
	host := requestPacket(t, "02:00:00:01:00:02")
	forwarded, err := state.request(cfg, [4]byte{10, 1, 0, 2}, "admin", host)
	if err != nil || forwarded == nil {
		t.Fatalf("admin request: %v", err)
	}
	if got := optionValue(forwarded, 82); !bytesEqual(got, []byte{5, 4, 192, 168, 49, 1}) {
		t.Fatalf("admin link selection = %v", got)
	}
	if forwarded, err = state.request(cfg, [4]byte{10, 1, 0, 2}, "oob", host); err != nil || forwarded != nil {
		t.Fatalf("host crossed onto OOB: %v %v", err, forwarded)
	}
	dpu := requestPacket(t, "02:00:00:01:00:03")
	forwarded, err = state.request(cfg, [4]byte{10, 1, 0, 2}, "oob", dpu)
	if err != nil || forwarded == nil {
		t.Fatalf("OOB request: %v", err)
	}
	if got := optionValue(forwarded, 82); !bytesEqual(got, []byte{5, 4, 192, 168, 50, 1}) {
		t.Fatalf("OOB link selection = %v", got)
	}
}

func TestRelayAddsOnlyFirmwareBootCompatibility(t *testing.T) {
	cfg := testConfig(t)
	reply := requestPacket(t, "02:00:00:01:00:03")
	reply[0] = 2
	replaceOption(reply, 53, []byte{2})
	result, boot := addBootstrap(reply, reply[28:34], []byte("PXEClient:Arch:00011"), []byte{0, 11}, cfg)
	if string(boot) != "aarch64/qcow-imager.efi" {
		t.Fatalf("boot = %q", boot)
	}
	if string(optionValue(result, 66)) != "192.168.50.231" {
		t.Fatalf("TFTP server = %q", optionValue(result, 66))
	}
	unknown := requestPacket(t, "02:00:00:99:00:03")
	unknown[0] = 2
	replaceOption(unknown, 53, []byte{2})
	_, boot = addBootstrap(unknown, unknown[28:34], []byte("PXEClient"), nil, cfg)
	if boot != nil {
		t.Fatalf("unknown hardware received bootstrap %q", boot)
	}
}

func requestPacket(t *testing.T, macText string) []byte {
	t.Helper()
	mac, err := net.ParseMAC(macText)
	if err != nil {
		t.Fatal(err)
	}
	message := make([]byte, 241)
	message[0] = 1
	message[2] = 6
	copy(message[28:34], mac)
	copy(message[236:240], []byte{99, 130, 83, 99})
	message[240] = 255
	message = appendOption(message, 53, []byte{1})
	return message
}
