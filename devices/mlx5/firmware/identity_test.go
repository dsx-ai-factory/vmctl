// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"encoding/binary"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
)

func TestBothClientsAndServerReportOnePersistentSerial(t *testing.T) {
	network := testNetwork()
	filesystem := testfs.New(t)
	authority := startTestAuthority(t, filesystem, packet.NewRouter(network["server"]))
	t.Cleanup(func() {
		if err := authority.Close(); err != nil {
			t.Error(err)
		}
	})
	host := NewClient(packet.NewRouter(network["host"]).Configuration(), true)
	dpu := NewClient(packet.NewRouter(network["dpu"]).Configuration(), false)
	var serial string
	for boot := range 2 {
		var first, second *control.Configuration
		until(t, func() bool {
			var hostReady, dpuReady bool
			first, hostReady = host.Poll()
			second, dpuReady = dpu.Poll()
			return hostReady && dpuReady
		})
		if !control.ValidSerial(first.Serial) || first.Serial != second.Serial || first.VPD() != second.VPD() {
			t.Fatalf("clients disagree on identity: %+v %+v", first, second)
		}
		if boot == 0 {
			serial = first.Serial
		} else if first.Serial != serial {
			t.Fatal("authority restart replaced the serial")
		}
		if authority.Read(Generation, 8) == 0 {
			t.Fatal("server snapshot unavailable")
		}
		var data [32]byte
		for offset := uint64(0); offset < uint64(len(data)); offset += 8 {
			binary.LittleEndian.PutUint64(data[offset:], authority.Read(Serial+offset, 8))
		}
		if string(data[:control.SerialLength]) != serial {
			t.Fatal("server reports a different serial")
		}
		for _, value := range data[control.SerialLength:] {
			if value != 0 {
				t.Fatal("server serial is not zero padded")
			}
		}
		if boot == 0 {
			if err := authority.Close(); err != nil {
				t.Fatal(err)
			}
			authority = startTestAuthority(t, filesystem, packet.NewRouter(network["server"]))
			host.Reset()
			dpu.Reset()
		}
	}
}

func TestConfigurationWireRejectsInvalidSerialAndReservedBytes(t *testing.T) {
	frame := configFrame{id: 1, reply: true, config: control.Configuration{
		DeviceID: 42, Serial: "VM00112233445566778899AABB",
		Snapshot: control.Snapshot{Mode: control.ZeroTrust, Generation: 1},
	}}
	encoded := frame.encode()
	if got, valid := decodeConfig(encoded); !valid || got != frame {
		t.Fatalf("valid serial did not survive transport: %+v %v", got, valid)
	}
	for _, offset := range []int{0, 18, 23, 60, 63, 64, 65, 66, 89, 90, 95, 96, 102, 103} {
		invalid := append([]byte(nil), encoded...)
		invalid[offset] = 0xff
		if _, valid := decodeConfig(invalid); valid {
			t.Fatalf("invalid byte at %d accepted", offset)
		}
	}
	request := configFrame{id: 2}.encode()
	if _, valid := decodeConfig(request); !valid {
		t.Fatal("empty request rejected")
	}
	request[64] = 'V'
	if _, valid := decodeConfig(request); valid {
		t.Fatal("client supplied an identity in a request")
	}
}
