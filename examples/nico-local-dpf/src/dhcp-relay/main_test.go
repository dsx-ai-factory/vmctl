// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelayEnablesIPv4Forwarding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ip_forward")
	if err := os.WriteFile(path, []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := enableIPv4Forwarding(path); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "1\n" {
		t.Fatalf("ip_forward = %q", contents)
	}
}

func TestRelayAcceptsAlreadyEnabledReadOnlyIPv4Forwarding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ip_forward")
	if err := os.WriteFile(path, []byte("1\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := enableIPv4Forwarding(path); err != nil {
		t.Fatal(err)
	}
}

func TestRelayReportsIPv4ForwardingFailure(t *testing.T) {
	err := enableIPv4Forwarding(filepath.Join(t.TempDir(), "missing", "ip_forward"))
	if err == nil || !strings.Contains(err.Error(), "read IPv4 forwarding state") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func testConfig(t *testing.T) relayConfig {
	t.Helper()
	environment := map[string]string{
		"NICO_LOCAL_RELAY_CLIENT_INTERFACES": "admin,oob",
		"NICO_LOCAL_RELAY_ADMIN_IP":          "192.168.49.1", "NICO_LOCAL_RELAY_BMC_IP": "192.168.50.1",
		"NICO_LOCAL_PXE_ADMIN_TFTP_IP": "192.168.49.231", "NICO_LOCAL_PXE_BMC_TFTP_IP": "192.168.50.231",
		"NICO_LOCAL_PXE_BMC_BOOT_URL": "http://192.168.50.201:8080/scout.efi", "NICO_LOCAL_HOST_ARCH": "x86_64",
		"NICO_LOCAL_DHCP_SERVER": "127.0.0.1:67",
		"NICO_SITE_UNBOUND_VIP":  "192.168.49.206",
		"NICO_LOCAL_HOST_LEASES": "02:00:00:01:00:02=192.168.49.5,02:00:00:02:00:02=192.168.49.6,02:00:00:03:00:02=192.168.49.7",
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
	if string(boot) != "aarch64/dpu-qcow-imager.efi" {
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

func TestModeledARMHostGetsDeterministicFirmwareAndIPXELeases(t *testing.T) {
	cfg := testConfig(t)
	cfg.hostBootFile = []byte("aarch64/ipxe.efi")

	for _, client := range []struct {
		name   string
		option []byte
	}{
		{name: "firmware"},
		{name: "exact chainloaded iPXE", option: []byte{1, 1}},
	} {
		t.Run(client.name, func(t *testing.T) {
			discover := requestPacket(t, "02:00:00:01:00:02")
			if client.option != nil {
				discover = appendOption(discover, 175, client.option)
			}
			offer, err := localHostReply(cfg, "admin", discover)
			if err != nil {
				t.Fatal(err)
			}
			assertHostLease(t, offer, 2)

			request := requestPacket(t, "02:00:00:01:00:02")
			replaceOption(request, 53, []byte{3})
			request = appendOption(request, 50, []byte{192, 168, 49, 5})
			request = appendOption(request, 54, cfg.adminLink[:])
			if client.option != nil {
				request = appendOption(request, 175, client.option)
			}
			ack, err := localHostReply(cfg, "admin", request)
			if err != nil {
				t.Fatal(err)
			}
			assertHostLease(t, ack, 5)
			if got := hostDHCPClient(request); got != map[bool]string{true: "ipxe", false: "firmware"}[client.option != nil] {
				t.Fatalf("client kind = %q", got)
			}
		})
	}
}

func TestRelayDropsMirroredNICoHostLease(t *testing.T) {
	cfg := testConfig(t)
	state := relayState{serverIDs: map[[4]byte][]byte{}, metadata: map[string]map[byte][]byte{}}
	relay := [4]byte{10, 1, 0, 2}
	reply := requestPacket(t, "02:00:00:01:00:02")
	reply[0] = 2
	copy(reply[24:28], relay[:])
	replaceOption(reply, 53, []byte{2})

	target, response, err := state.reply(cfg, relay, reply)
	if err != nil {
		t.Fatal(err)
	}
	if target != "" || response != nil {
		t.Fatalf("mirrored NICo host lease escaped: target=%q response=%v", target, response)
	}
}

func TestScoutLeaseRenewalRetainsSiteDNSAndNativeBootSelection(t *testing.T) {
	cfg := testConfig(t)
	cfg.hostBootFile = []byte("aarch64/ipxe.efi")
	request := requestPacket(t, "02:00:00:01:00:02")
	replaceOption(request, 53, []byte{3})
	copy(request[12:16], []byte{192, 168, 49, 5})
	request = appendOption(request, 55, []byte{1, 3, 6})
	ack, err := localHostReply(cfg, "admin", request)
	if err != nil {
		t.Fatal(err)
	}
	assertHostLease(t, ack, 5)
}

func TestRelayRequiresValidSiteResolver(t *testing.T) {
	for _, value := range []string{"", "not-an-address", "2001:db8::1"} {
		t.Run(value, func(t *testing.T) {
			environment := map[string]string{
				"NICO_LOCAL_RELAY_CLIENT_INTERFACES": "admin,oob",
				"NICO_LOCAL_RELAY_ADMIN_IP":          "192.168.49.1",
				"NICO_SITE_UNBOUND_VIP":              value,
			}
			_, err := configFromEnvironment(func(name string) string { return environment[name] })
			want := "NICO_SITE_UNBOUND_VIP must be an IPv4 address"
			if value == "" {
				want = "NICO_SITE_UNBOUND_VIP is required"
			}
			if err == nil || err.Error() != want {
				t.Fatalf("error = %v, want %q", err, want)
			}
		})
	}
}

func TestLocalHostLeaseRejectsRequestsOutsideTheDeclaredModel(t *testing.T) {
	cfg := testConfig(t)
	request := requestPacket(t, "02:00:00:01:00:02")

	if response, err := localHostReply(cfg, "oob", request); err != nil || response != nil {
		t.Fatalf("host received lease on OOB: response=%v error=%v", response, err)
	}
	unknown := requestPacket(t, "02:00:00:99:00:02")
	if response, err := localHostReply(cfg, "admin", unknown); err != nil || response != nil {
		t.Fatalf("unknown host received lease: response=%v error=%v", response, err)
	}
	replaceOption(request, 53, []byte{3})
	request = appendOption(request, 50, []byte{192, 168, 49, 99})
	if response, err := localHostReply(cfg, "admin", request); err != nil || response != nil {
		t.Fatalf("host received wrong requested address: response=%v error=%v", response, err)
	}
}

func TestRelayRequiresExactModeledHostLeaseSet(t *testing.T) {
	environment := map[string]string{
		"NICO_LOCAL_RELAY_CLIENT_INTERFACES": "admin,oob",
		"NICO_LOCAL_RELAY_ADMIN_IP":          "192.168.49.1",
		"NICO_LOCAL_RELAY_BMC_IP":            "192.168.50.1",
		"NICO_LOCAL_PXE_ADMIN_TFTP_IP":       "192.168.49.231",
		"NICO_LOCAL_PXE_BMC_TFTP_IP":         "192.168.50.231",
		"NICO_LOCAL_PXE_BMC_BOOT_URL":        "http://192.168.50.201:8080/scout.efi",
		"NICO_LOCAL_HOST_ARCH":               "aarch64",
		"NICO_LOCAL_DHCP_SERVER":             "127.0.0.1:67",
		"NICO_SITE_UNBOUND_VIP":              "192.168.49.206",
		"NICO_LOCAL_HOST_LEASES":             "02:00:00:01:00:02=192.168.49.5",
	}
	_, err := configFromEnvironment(func(name string) string { return environment[name] })
	if err == nil || !strings.Contains(err.Error(), "exactly the three modeled host MACs") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertHostLease(t *testing.T, response []byte, messageType byte) {
	t.Helper()
	if response == nil {
		t.Fatal("host did not receive a local lease")
	}
	if got := net.IP(response[16:20]).String(); got != "192.168.49.5" {
		t.Fatalf("lease = %s", got)
	}
	if got := net.IP(response[20:24]).String(); got != "192.168.49.231" {
		t.Fatalf("next server = %s", got)
	}
	if !allZero(response[24:28]) {
		t.Fatalf("reply retained relay address %v", response[24:28])
	}
	if got := optionValue(response, 53); !bytesEqual(got, []byte{messageType}) {
		t.Fatalf("message type = %v", got)
	}
	if got := optionValue(response, 6); !bytesEqual(got, []byte{192, 168, 49, 206}) {
		t.Fatalf("site DNS servers = %v", got)
	}
	if got := string(optionValue(response, 67)); got != "aarch64/ipxe.efi" {
		t.Fatalf("boot target = %q", got)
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
