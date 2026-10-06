// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func TestFullVFQueueDoesNotBlockOtherFunctions(t *testing.T) {
	for _, destination := range []uint16{0, 2} {
		raw := &peers{members: []device.PeerInfo{{ID: "d", Port: "dpu"}}}
		f := NewFunctions(raw)
		stalled, err := f.OpenPeer(1, 1, "dpu")
		if err != nil {
			t.Fatal(err)
		}
		defer stalled.Close()
		healthy, err := f.OpenPeer(destination, destination, "dpu")
		if err != nil {
			t.Fatal(err)
		}
		defer healthy.Close()
		for range limits.SoftwareQueueDepth + 2 {
			raw.rx = append(raw.rx, device.Message{From: "d", Data: encode(1, make([]byte, 60))})
		}
		want := bytes.Repeat([]byte{0x42}, 60)
		raw.rx = append(raw.rx, device.Message{From: "d", Data: encode(destination, want)})
		var got []byte
		for range limits.SoftwareQueueDepth/64 + 3 {
			if frame, ok := healthy.TryReceive(); ok {
				got = frame
				break
			}
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("function %d blocked by full VF queue", destination)
		}
		if len(f.queues[1]) != limits.SoftwareQueueDepth {
			t.Fatal("overflow changed retained queue capacity")
		}
	}
}

func TestFullPacketRouterQueueDoesNotBlockControl(t *testing.T) {
	raw := &peers{}
	for range limits.SoftwareQueueDepth + 2 {
		raw.rx = append(raw.rx, device.Message{From: "d", Data: encode(1, make([]byte, 60))})
	}
	want := []byte("control after packet overflow")
	raw.rx = append(raw.rx, device.Message{From: "d", Data: want})
	router := NewRouter(raw)
	for range limits.SoftwareQueueDepth/64 + 3 {
		if message, ok := router.Control().TryReceive(); ok {
			if !bytes.Equal(message.Data, want) {
				t.Fatal("control message changed")
			}
			return
		}
	}
	t.Fatal("control message blocked by full packet queue")
}
