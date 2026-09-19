// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package native

import (
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

func TestRegistrationRequiresExactlyOneFactory(t *testing.T) {
	t.Cleanup(resetRegistration)
	if _, err := open("unused"); err == nil || err.Error() != "native device has no registered model factory" {
		t.Fatalf("missing factory: %v", err)
	}
	want := "native device must register exactly one model factory"
	if err := Register(nil); err == nil || err.Error() != want {
		t.Fatalf("nil factory: %v", err)
	}
	factory := func(string, device.Host, device.Peers, device.VMD) (device.Model, error) { return nil, nil }
	if err := Register(factory); err != nil {
		t.Fatal(err)
	}
	if err := Register(factory); err == nil || err.Error() != want {
		t.Fatalf("duplicate factory: %v", err)
	}
}

func resetRegistration() {
	registration.Lock()
	registration.factory = nil
	registration.definition = nil
	registration.Unlock()
}
