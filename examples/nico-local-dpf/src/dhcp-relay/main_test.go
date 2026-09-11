// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"testing"
)

func testEnvironment() map[string]string {
	return map[string]string{
		"NICO_LOCAL_PXE_ADMIN_TFTP_IP": "192.168.49.231", "NICO_LOCAL_PXE_BMC_TFTP_IP": "192.168.50.231",
		"NICO_LOCAL_HOST_ARCH":   "x86_64",
		"NICO_LOCAL_DHCP_SERVER": "127.0.0.1:67",
		"NICO_SITE_UNBOUND_VIP":  "192.168.49.206",
		"NICO_LOCAL_HOST_LEASES": "02:00:00:01:00:02=192.168.49.5,02:00:00:02:00:02=192.168.49.6,02:00:00:03:00:02=192.168.49.7",
	}
}

func testInterfaceIPv4(name string) ([4]byte, error) {
	switch name {
	case "admin":
		return [4]byte{192, 168, 49, 1}, nil
	case "oob":
		return [4]byte{192, 168, 50, 1}, nil
	default:
		return [4]byte{}, fmt.Errorf("unexpected interface %q", name)
	}
}

func testConfig(t *testing.T) relayConfig {
	t.Helper()
	environment := testEnvironment()
	cfg, err := configFromEnvironment(func(name string) string { return environment[name] }, testInterfaceIPv4)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRelayUsesAttachedInterfaceAddresses(t *testing.T) {
	environment := testEnvironment()
	// Old manifests may still pass these variables. They must not override
	// the actual interfaces, which are the sole source of relay addresses.
	environment["NICO_LOCAL_RELAY_ADMIN_IP"] = "192.0.2.1"
	environment["NICO_LOCAL_RELAY_BMC_IP"] = "192.0.2.2"
	cfg, err := configFromEnvironment(func(name string) string { return environment[name] }, testInterfaceIPv4)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.adminLink != [4]byte{192, 168, 49, 1} || cfg.oobLink != [4]byte{192, 168, 50, 1} {
		t.Fatalf("relay addresses = admin %v, OOB %v", cfg.adminLink, cfg.oobLink)
	}
}

func TestRelayReportsMissingInterface(t *testing.T) {
	environment := testEnvironment()
	cause := errors.New("missing test interface")
	for _, name := range []string{"admin", "oob"} {
		t.Run(name, func(t *testing.T) {
			_, err := configFromEnvironment(func(key string) string { return environment[key] }, func(iface string) ([4]byte, error) {
				if iface == name {
					return [4]byte{}, cause
				}
				return testInterfaceIPv4(iface)
			})
			label := map[string]string{"admin": "admin", "oob": "OOB"}[name]
			want := "read " + label + " relay address: missing test interface"
			if !errors.Is(err, cause) || err.Error() != want {
				t.Fatalf("error = %v, want %q wrapping original cause", err, want)
			}
		})
	}
}

func TestRelayKeepsAdminAndOOBRequestsOnTheirDeclaredLinks(t *testing.T) {
	cfg := testConfig(t)
	state := relayState{metadata: map[string]bootMetadata{}}
	host := requestPacket(t, "02:00:00:01:00:02")
	forwarded, err := state.request(cfg, [4]byte{10, 1, 0, 2}, "admin", host)
	if err != nil || forwarded == nil {
		t.Fatalf("admin request: %v", err)
	}
	if got := optionValue(forwarded, 82); !bytes.Equal(got, []byte{5, 4, 192, 168, 49, 1}) {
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
	if got := optionValue(forwarded, 82); !bytes.Equal(got, []byte{5, 4, 192, 168, 50, 1}) {
		t.Fatalf("OOB link selection = %v", got)
	}
}

func TestRelayUsesConfiguredHostLeasesForIdentity(t *testing.T) {
	cfg := testConfig(t)
	host := requestPacket(t, "02:00:00:04:00:02")
	cfg.hostLeases = map[string][4]byte{string(host[28:34]): {192, 168, 49, 8}}
	state := relayState{metadata: map[string]bootMetadata{}}
	relay := [4]byte{10, 1, 0, 2}
	forwarded, err := state.request(cfg, relay, "admin", host)
	if err != nil || forwarded == nil {
		t.Fatalf("configured host was not forwarded for discovery: packet=%v error=%v", forwarded, err)
	}
	if got := optionValue(forwarded, 82); !bytes.Equal(got, []byte{5, 4, 192, 168, 49, 1}) {
		t.Fatalf("configured host link selection = %v", got)
	}
	host[0] = 2
	copy(host[24:28], relay[:])
	target, reply, err := state.reply(cfg, relay, host)
	if err != nil || target != "" || reply != nil {
		t.Fatalf("configured host received a competing upstream lease: target=%q packet=%v error=%v", target, reply, err)
	}
}

func TestRelayUsesNICoNBPForARMPXE(t *testing.T) {
	for _, mac := range []string{"02:00:00:01:00:03", "02:00:00:99:00:03"} {
		t.Run(mac, func(t *testing.T) {
			cfg := testConfig(t)
			state := relayState{metadata: map[string]bootMetadata{}}
			relay := [4]byte{10, 1, 0, 2}
			for _, ipxe := range []bool{false, true} {
				discover := requestPacket(t, mac)
				discover = appendOption(discover, 60, []byte("PXEClient:Arch:00011"))
				discover = appendOption(discover, 93, []byte{0, 11})
				if ipxe {
					discover = appendOption(discover, 175, []byte{1, 1})
				}
				forwarded, err := state.request(cfg, relay, "oob", discover)
				if err != nil || forwarded == nil {
					t.Fatalf("forward discover: packet=%v error=%v", forwarded, err)
				}
				for _, messageType := range []byte{2, 5} {
					reply := bytes.Clone(forwarded)
					reply[0] = 2
					replaceOption(reply, 53, []byte{messageType})
					copy(reply[16:20], []byte{192, 168, 50, 8})
					target, result, err := state.reply(cfg, relay, reply)
					if err != nil || target != "oob" || result == nil {
						t.Fatalf("forward reply: target=%q packet=%v error=%v", target, result, err)
					}
					if got := string(optionValue(result, 67)); got != "aarch64/ipxe.efi" {
						t.Fatalf("ipxe=%v message=%d: boot = %q, want NICo NBP", ipxe, messageType, got)
					}
					if got := string(optionValue(result, 66)); got != "192.168.50.231" {
						t.Fatalf("TFTP server = %q", got)
					}
					if !bytes.Equal(result[20:24], cfg.oobPXE[:]) || !bytes.Equal(result[16:20], reply[16:20]) {
						t.Fatal("next-server or NICo-assigned lease was lost")
					}
				}
			}
		})
	}
}

func TestRelayLeavesNonPXEBootInformationAlone(t *testing.T) {
	for _, client := range []struct {
		class string
		arch  []byte
	}{
		{class: "HTTPClient:Arch:00011", arch: []byte{0, 11}},
		{class: "PXEClient:Arch:00007", arch: []byte{0, 7}},
		{class: "PXEClient:Arch:00011"},
		{class: "NVIDIA/BF/BMC"},
		{class: ""},
	} {
		t.Run(client.class, func(t *testing.T) {
			cfg := testConfig(t)
			reply := requestPacket(t, "02:00:00:01:00:03")
			relay := [4]byte{10, 1, 0, 2}
			state := relayState{metadata: map[string]bootMetadata{
				string(reply[28:34]): {class: []byte(client.class), architecture: client.arch},
			}}
			reply[0] = 2
			copy(reply[24:28], relay[:])
			replaceOption(reply, 53, []byte{2})
			_, result, err := state.reply(cfg, relay, reply)
			if err != nil || result == nil {
				t.Fatalf("forward reply: packet=%v error=%v", result, err)
			}
			if optionValue(result, 67) != nil || !allZero(result[20:24]) {
				t.Fatalf("relay invented a boot target: %q", optionValue(result, 67))
			}
		})
	}
}

func TestARMPXETransportPreservesUpstreamBootFields(t *testing.T) {
	for _, field := range []string{"boot URL", "empty boot option", "BOOTP filename", "overloaded options"} {
		t.Run(field, func(t *testing.T) {
			reply := requestPacket(t, "02:00:00:01:00:03")
			reply[0] = 2
			replaceOption(reply, 53, []byte{2})
			switch field {
			case "boot URL":
				reply = appendOption(reply, 67, []byte("http://192.168.50.201:8080/nico-selected.efi"))
			case "empty boot option":
				reply = appendOption(reply, 67, []byte{})
			case "BOOTP filename":
				copy(reply[108:236], "nico-selected.efi")
			case "overloaded options":
				reply = appendOption(reply, 52, []byte{1})
			}
			before := bytes.Clone(reply)
			result, boot := addARMPXETransport(reply, bootMetadata{class: []byte("PXEClient:Arch:00011"), architecture: []byte{0, 11}}, [4]byte{192, 168, 50, 231})
			if boot != nil || !bytes.Equal(result, before) {
				t.Fatalf("upstream boot fields changed: boot=%q packet=%v", boot, result)
			}
		})
	}
}

func TestDPUHandshakePreservesRelayAndFirmwareMetadata(t *testing.T) {
	cfg := testConfig(t)
	state := relayState{metadata: map[string]bootMetadata{}}
	relay := [4]byte{10, 1, 0, 2}
	discover := requestPacket(t, "02:00:00:01:00:03")
	class, arch := []byte("PXEClient:Arch:00011"), []byte{0, 11}
	discover = appendOption(discover, 60, class)
	discover = appendOption(discover, 93, arch)
	forwarded, err := state.request(cfg, relay, "oob", discover)
	if err != nil || forwarded == nil {
		t.Fatalf("forward discover: packet=%v error=%v", forwarded, err)
	}
	if !bytes.Equal(forwarded[24:28], relay[:]) || forwarded[3] != 1 {
		t.Fatalf("missing upstream relay address or hop count: %v", forwarded[:28])
	}
	serverID := []byte{10, 1, 0, 67}
	forwarded[0] = 2
	replaceOption(forwarded, 53, []byte{2})
	forwarded = appendOption(forwarded, 54, serverID)
	// A real upstream boot decision must survive the lab compatibility path.
	bootURL := []byte("http://192.168.50.201:8080/public/blobs/internal/aarch64/ipxe.efi")
	forwarded = appendOption(forwarded, 67, bootURL)
	target, offer, err := state.reply(cfg, relay, forwarded)
	if err != nil || target != "oob" || offer == nil {
		t.Fatalf("forward offer: target=%q packet=%v error=%v", target, offer, err)
	}
	if !allZero(offer[24:28]) || optionValue(offer, 82) != nil || !bytes.Equal(optionValue(offer, 54), cfg.oobLink[:]) {
		t.Fatalf("incorrect downstream relay metadata: %v", offer)
	}
	if !bytes.Equal(optionValue(offer, 67), bootURL) {
		t.Fatalf("NICo boot decision was replaced: %q", optionValue(offer, 67))
	}
	request := requestPacket(t, "02:00:00:01:00:03")
	replaceOption(request, 53, []byte{3})
	request = appendOption(request, 54, cfg.oobLink[:])
	forwarded, err = state.request(cfg, relay, "oob", request)
	if err != nil || forwarded == nil {
		t.Fatalf("forward request: packet=%v error=%v", forwarded, err)
	}
	for code, want := range map[byte][]byte{54: serverID, 60: class, 93: arch} {
		if !bytes.Equal(optionValue(forwarded, code), want) {
			t.Fatalf("DHCP request option %d = %v, want %v", code, optionValue(forwarded, code), want)
		}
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
	state := relayState{metadata: map[string]bootMetadata{}}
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
			environment := testEnvironment()
			environment["NICO_SITE_UNBOUND_VIP"] = value
			_, err := configFromEnvironment(func(name string) string { return environment[name] }, testInterfaceIPv4)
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

func TestRelayAcceptsConfiguredHostLeaseSet(t *testing.T) {
	environment := testEnvironment()
	environment["NICO_LOCAL_HOST_LEASES"] = "02:00:00:04:00:02=192.168.49.8"
	cfg, err := configFromEnvironment(func(name string) string { return environment[name] }, testInterfaceIPv4)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.hostLeases) != 1 {
		t.Fatalf("unexpected configured leases: %v", cfg.hostLeases)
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
	if got := optionValue(response, 53); !bytes.Equal(got, []byte{messageType}) {
		t.Fatalf("message type = %v", got)
	}
	if got := optionValue(response, 6); !bytes.Equal(got, []byte{192, 168, 49, 206}) {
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
