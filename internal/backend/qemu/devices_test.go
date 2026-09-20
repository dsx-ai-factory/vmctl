// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestNativeDevicesKeepIndependentMembership(t *testing.T) {
	var attachments []domain.DeviceAttachment
	for i := 0; i < 2; i++ {
		attachments = append(attachments, domain.DeviceAttachment{
			Port: "left", Library: fmt.Sprintf("/devices/%d.so", i),
			Descriptor: domain.DeviceDescriptor{Ports: []string{"left", "right"}, VendorID: 4660, DeviceID: 4592, BARSize: 4096},
			Policy:     transport.Config{Version: 1, BindingID: fmt.Sprintf("local%d", i), Port: "left", PeerID: fmt.Sprintf("remote%d", i), Network: "unix", Address: fmt.Sprintf("/run/device%d.sock", i), Server: true},
		})
	}
	request := startRequest(domain.Machine{Devices: attachments}, domain.NetworkAttachment{}, backend.StartOptions{})
	if len(request.Devices) != 2 {
		t.Fatalf("devices=%d", len(request.Devices))
	}
	for i, got := range request.Devices {
		want := attachments[i]
		if got.Library != want.Library || got.VendorID != want.Descriptor.VendorID || got.DeviceID != want.Descriptor.DeviceID || got.BARSize != want.Descriptor.BARSize || got.Configuration.Port != want.Port || len(got.Configuration.Peers) != 1 || got.Configuration.Peers[0].Port != "right" || !reflect.DeepEqual(got.Configuration.Peers[0].Transport, want.Policy) {
			t.Fatalf("device %d lost its library, PCI identity or peer authorization", i)
		}
	}
}

func TestNativePairPolicyBecomesCoreMembership(t *testing.T) {
	for _, port := range []string{"host", "bmc"} {
		peerPort := "host"
		if port == "host" {
			peerPort = "bmc"
		}
		policy := transport.Config{Version: 1, BindingID: "local", Port: port, PeerID: "remote", Network: "tcp", Address: "192.0.2.1:7443", Server: port == "host"}
		attachment := domain.DeviceAttachment{Port: port, Library: "/devices/model.so", Descriptor: domain.DeviceDescriptor{Ports: []string{"host", "bmc"}}, Policy: policy}
		request := startRequest(domain.Machine{Devices: []domain.DeviceAttachment{attachment}}, domain.NetworkAttachment{}, backend.StartOptions{})
		got := request.Devices[0].Configuration
		if got.Port != port || len(got.Peers) != 1 || got.Peers[0].Port != peerPort || !reflect.DeepEqual(got.Peers[0].Transport, policy) {
			t.Fatalf("incorrect core membership for %s", port)
		}
	}
}

func TestNativeThreePortMembershipReachesLaunch(t *testing.T) {
	attachment := domain.DeviceAttachment{Port: "dpu", Library: "/devices/model.so", Descriptor: domain.DeviceDescriptor{Ports: []string{"host", "dpu", "server"}}}
	for _, remote := range []string{"host", "server"} {
		attachment.Peers = append(attachment.Peers, transport.PeerConfig{Port: remote, Transport: transport.Config{BindingID: "dpu-id", Port: "dpu", PeerID: remote + "-id", Network: "unix", Address: "@" + remote}})
	}
	request := startRequest(domain.Machine{Devices: []domain.DeviceAttachment{attachment}}, domain.NetworkAttachment{}, backend.StartOptions{})
	if got := request.Devices[0].Configuration; got.Port != "dpu" || !reflect.DeepEqual(got.Peers, attachment.Peers) {
		t.Fatal("launch dropped or replaced authorized local peers")
	}
}

func TestInvalidNativePortCountDoesNotBecomeEmptyMembership(t *testing.T) {
	for _, ports := range [][]string{nil, {"host"}, {"a", "b", "c", "d"}} {
		attachment := domain.DeviceAttachment{Port: "host", Descriptor: domain.DeviceDescriptor{Ports: ports}}
		request := startRequest(domain.Machine{Devices: []domain.DeviceAttachment{attachment}}, domain.NetworkAttachment{}, backend.StartOptions{})
		if err := request.Devices[0].Configuration.Validate(); err == nil {
			t.Fatalf("invalid ports %q became valid empty membership", ports)
		}
	}
}
