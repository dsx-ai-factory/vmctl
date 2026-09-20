// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package deviceartifact_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
)

func TestDevicePortMembership(t *testing.T) {
	for _, ports := range [][]string{{"left", "right"}, {"host", "dpu", "server"}} {
		b := fixture(t)
		b.Metadata.Device.Ports = ports
		encoded, err := deviceartifact.Encode(b.Metadata)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := deviceartifact.Decode(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decoded.Device.Ports, ports) {
			t.Fatal("package changed declared ports")
		}
	}
}

func TestInvalidDevicePorts(t *testing.T) {
	for _, ports := range [][]string{nil, {"one"}, {"a", "b", "c", "d"}, {"same", "same"}, {"a", "b", "a"}, {"a", "a", "b"}, {"a", "b", "b"}, {"a", "b", ""}, {"a", "b", "../bad"}, {"a", "b", strings.Repeat("x", 65)}} {
		b := fixture(t)
		b.Metadata.Device.Ports = ports
		want := "device manifest requires ABI 1, two or three distinct ports, PCI IDs and a power-of-two BAR size"
		if err := b.Metadata.Validate(); err == nil || err.Error() != want {
			t.Fatalf("ports=%q: %v; want %s", ports, err, want)
		}
	}
}
