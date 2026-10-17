// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package hostcheck

import (
	"os"
	"os/exec"
	"testing"
)

func TestInspectRequiresOnlyHostQEMUArchitecture(t *testing.T) {
	for _, test := range []struct {
		host         string
		requiredQEMU string
	}{
		{host: "amd64", requiredQEMU: "qemu"},
		{host: "arm64", requiredQEMU: "qemu-arm64"},
	} {
		t.Run(test.host, func(t *testing.T) {
			client := NewLive()
			client.HostArchitecture = test.host
			client.lookPath = func(name string) (string, error) {
				if name == "qemu-system-x86_64" || name == "qemu-system-aarch64" {
					return "", exec.ErrNotFound
				}
				return "/usr/bin/" + name, nil
			}
			checks, err := client.Inspect()
			if err != nil {
				t.Fatal(err)
			}
			for _, check := range checks[:2] {
				if check.Required != (check.Name == test.requiredQEMU) {
					t.Fatalf("QEMU check = %#v, required host check %q", check, test.requiredQEMU)
				}
				if check.Available {
					t.Fatalf("QEMU availability = %#v", check)
				}
			}
		})
	}
}

func TestInspectDoesNotAcceptDistroPasstAsManagedDependency(t *testing.T) {
	client := NewLive()
	client.lookPath = func(name string) (string, error) {
		if name == "/usr/local/lib/vm/passt/2026_01_20.386b5f5/passt" {
			return "", &os.PathError{Op: "stat", Path: name, Err: os.ErrNotExist}
		}
		return "/usr/bin/" + name, nil
	}
	checks, err := client.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range checks {
		if check.Name == "passt" {
			if !check.Required || check.Available {
				t.Fatalf("distro passt satisfied managed dependency: %+v", check)
			}
			return
		}
	}
	t.Fatal("missing required passt check")
}
