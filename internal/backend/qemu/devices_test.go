// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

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
