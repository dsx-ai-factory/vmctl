// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
)

func TestBootWithoutFirmwarePeer(t *testing.T) {
	p, err := control.ParseBootParameters(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	var boot Boot
	if err := boot.Start(testfs.New(t), p, "host", nil); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := boot.Close(); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-boot.done:
	case <-time.After(5 * time.Second):
		t.Fatal("local boot did not finish")
	}
	if err := boot.Check(); err != nil {
		t.Fatal(err)
	}
	c, ready := boot.Available()
	if !ready || c.Effective.VFs != 2 || c.Mode != control.ZeroTrust || c.Serial == "" {
		t.Fatalf("boot snapshot: %+v, %v", c, ready)
	}
}

func TestBootFailureReportedOnce(t *testing.T) {
	var boot Boot
	// Missing filesystem capability must fail on the event path, not wait for shutdown.
	if err := boot.Start(nil, control.BootParameters{Mode: control.ZeroTrust}, "host", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-boot.done:
	case <-time.After(5 * time.Second):
		t.Fatal("boot failure did not finish")
	}
	if err := boot.Check(); err == nil || !strings.Contains(err.Error(), "device port: host") {
		t.Fatalf("boot failure: %v", err)
	}
	if _, ready := boot.Available(); ready {
		t.Fatal("failed boot became ready")
	}
	if err := boot.Check(); err != nil {
		t.Fatalf("reported twice: %v", err)
	}
	if err := boot.Close(); err != nil {
		t.Fatalf("shutdown repeated terminal failure: %v", err)
	}
}
