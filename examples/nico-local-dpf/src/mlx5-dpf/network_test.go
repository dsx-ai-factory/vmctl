// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
)

func TestInterceptsFollowEffectiveDeviceState(t *testing.T) {
	for _, count := range []uint16{0, 2, 16} {
		var calls []string
		n := network{run: func(_ context.Context, name string, args ...string) error {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return nil
		}}
		c := control.Configuration{Saved: control.PCISettings{SRIOV: true, VFs: 16},
			Effective: control.PCISettings{SRIOV: true, VFs: count}}
		if err := n.apply(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		all := strings.Join(calls, "\n")
		if strings.Count(all, " add-port ") != int(count)+1 || strings.Count(all, " del-port ") != 16-int(count) {
			t.Fatalf("effective=%d: unexpected attachments:\n%s", count, all)
		}
		if !strings.Contains(all, "add-port br-vpc mlx5h0") {
			t.Fatal(all)
		}
		if count > 0 && !strings.Contains(all, "bridge-uplink pvf0 -- --may-exist add-port br-vf0 mlx5h1") {
			t.Fatal(all)
		}
		for _, forbidden := range []string{"br-sfc", "br-hbn", "ovs-ofctl", "mlx5d0", "tc ", "del-br", "address", "route"} {
			if strings.Contains(all, forbidden) {
				t.Fatalf("adapter changed DPF/OS policy: %s", all)
			}
		}
	}
}

func TestReconcileStopsOnFailure(t *testing.T) {
	cause := errors.New("OVS unavailable")
	calls := 0
	n := network{run: func(context.Context, string, ...string) error { calls++; return cause }}
	if err := n.apply(t.Context(), control.Configuration{}); !errors.Is(err, cause) || calls != 1 {
		t.Fatalf("calls=%d error=%v", calls, err)
	}
}
