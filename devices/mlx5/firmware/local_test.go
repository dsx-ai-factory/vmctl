// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type localNotifier struct{}

func (localNotifier) Notify() {}
func TestConsolidatedAuthorityLocalDPUAndRemoteHost(t *testing.T) {
	network := testNetworkWithRoster("host", "dpu")
	remote := packet.NewRouter(network["dpu"])
	authority, local, err := LocalAuthority(remote, network["dpu"], localNotifier{})
	if err != nil {
		t.Fatal(err)
	}
	a := startTestAuthority(t, testfs.New(t), authority)
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	dpu := NewClient(local.Configuration(), false)
	hostRouter := packet.NewRouter(network["host"])
	host := NewClient(AuthorityPeers(hostRouter.Configuration()), true)
	until(t, func() bool { _, a := dpu.Poll(); _, b := host.Poll(); return a && b })
	if host.Trusted() {
		t.Fatal("host starts trusted")
	}
	c, ready := dpu.Poll()
	if !ready {
		t.Fatal("DPU not ready")
	}
	request := control.Request{Operation: control.SetMode, ID: 42, Generation: c.Generation, Mode: control.TrustedHost}.Encode()
	if local.Control().TrySend(localServer, request[:]) != device.SendQueued {
		t.Fatal("local request failed")
	}
	until(t, func() bool {
		m, ok := local.Control().TryReceive()
		if !ok {
			return false
		}
		r, valid := control.DecodeResponse(m.Data)
		if !valid || r.Status != control.OK {
			t.Fatalf("response=%+v", r)
		}
		return true
	})
	until(t, host.Trusted)
	if _, ready := host.Available(); !ready {
		t.Fatal("connected authority unavailable")
	}
	network["dpu"].offline.Store(true)
	if host.Trusted() {
		t.Fatal("disconnected authority retained privilege")
	}
	if _, ready := host.Available(); ready {
		t.Fatal("disconnected authority retained readiness")
	}
	network["dpu"].offline.Store(false)
	until(t, func() bool { _, ready := host.Available(); return ready })
}
func TestLocalAuthorityRejectsUnauthorizedAndBoundsQueues(t *testing.T) {
	network := testNetworkWithRoster("host", "dpu")
	_, client, err := LocalAuthority(packet.NewRouter(network["dpu"]), network["dpu"], localNotifier{})
	if err != nil {
		t.Fatal(err)
	}
	if client.Control().TrySend("host", []byte{1}) != device.SendUnauthorized {
		t.Fatal("local caller escaped")
	}
	for range 64 {
		if client.Control().TrySend(localServer, []byte{1}) != device.SendQueued {
			t.Fatal("early backpressure")
		}
	}
	if client.Control().TrySend(localServer, []byte{1}) != device.SendFull {
		t.Fatal("unbounded queue")
	}
}

func TestConsolidatedAuthoritySecondDPUManagement(t *testing.T) {
	network := testNetworkWithRoster("host", "dpu", "dpu-b")
	authority, local, err := LocalAuthority(packet.NewRouter(network["dpu"]), network["dpu"], localNotifier{})
	if err != nil {
		t.Fatal(err)
	}
	a := startTestAuthority(t, testfs.New(t), authority)
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	primary := NewClient(local.Configuration(), false)
	secondaryRouter := packet.NewRouter(network["dpu-b"])
	secondary := NewClient(AuthorityPeers(secondaryRouter.Configuration()), false)
	host := NewClient(AuthorityPeers(packet.NewRouter(network["host"]).Configuration()), true)
	until(t, func() bool { _, a := primary.Poll(); _, b := secondary.Poll(); _, c := host.Poll(); return a && b && c })
	first, _ := primary.Poll()
	second, _ := secondary.Poll()
	if first.DeviceID != second.DeviceID || first.Generation != second.Generation {
		t.Fatal("physical ports have different authority state")
	}
	controlPeers := AuthorityPeers(secondaryRouter.Control())
	request := control.Request{Operation: control.SetMode, ID: 43, Generation: second.Generation, Mode: control.TrustedHost}.Encode()
	var sent bool
	for _, peer := range controlPeers.List() {
		if peer.Port == "server" {
			sent = controlPeers.TrySend(peer.ID, request[:]) == device.SendQueued
		}
	}
	if !sent {
		t.Fatal("second physical port cannot reach authority")
	}
	until(t, func() bool {
		message, ok := controlPeers.TryReceive()
		if !ok {
			return false
		}
		response, valid := control.DecodeResponse(message.Data)
		if !valid || response.Status != control.OK {
			t.Fatalf("second port management: %+v", response)
		}
		return true
	})
	until(t, host.Trusted)
	until(t, func() bool {
		a, x := primary.Poll()
		b, y := secondary.Poll()
		return x && y && a.Mode == control.TrustedHost && b.Mode == control.TrustedHost && a.Generation == b.Generation
	})
}
