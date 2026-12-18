// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stackbundle

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
)

func TestHostCPUIdentity(t *testing.T) {
	const arm = "processor : 0\nCPU implementer : 0x41\nCPU part : 0xd4f\nCPU variant : 0x1\nCPU revision : 2"
	const x86 = "processor : 0\nvendor_id : GenuineIntel\ncpu family : 6\nmodel : 143\nstepping : 8\nmodel name : Example CPU"
	for _, tc := range []struct{ info, want string }{
		{arm + "\n\n" + arm, "CPU implementer 0x41, CPU part 0xd4f, CPU variant 0x1, CPU revision 2"},
		{x86, "vendor_id GenuineIntel, cpu family 6, model 143, stepping 8, model name Example CPU"},
	} {
		if got, err := cpuIdentity(tc.info); err != nil || got != tc.want {
			t.Fatalf("identity %q, %v", got, err)
		}
	}
	for _, info := range []string{"", "processor : 0\nCPU implementer : 0x41"} {
		if _, err := cpuIdentity(info); err == nil {
			t.Fatal("accepted incomplete processor")
		}
	}
}

func TestHostCPUSelection(t *testing.T) {
	for _, tc := range []struct {
		accel, model, cpu string
		check             bool
	}{
		{"kvm", "host", "A", true},
		{"kvm", "host,sve=off", "A", true},
		{"kvm", "", "A", true},
		{"kvm", "host", "", false},
		{"kvm", "qemu64", "A", false},
		{"tcg", "", "A", false},
		{"tcg", "host", "A", false},
	} {
		m := Machine{Accelerator: tc.accel, Spec: domain.Machine{CPUModel: tc.model}, HostCPU: tc.cpu}
		called := false
		if err := checkHostCPUs(t.Context(), Bundle{Machines: map[string]Machine{"vm": m}}, func() (string, error) { called = true; return "A", nil }); err != nil || called != tc.check {
			t.Fatalf("%+v checked=%v err=%v", tc, called, err)
		}
	}
}

func TestHostCPUPreflight(t *testing.T) {
	s, path, _ := fixture(t)
	freeze := s.WithFrozen
	s.WithFrozen = func(ctx context.Context, ids []string, fn func([]domain.Machine) error) error {
		return freeze(ctx, ids, func(ms []domain.Machine) error {
			for i := range ms {
				ms[i].Runtime.Accelerator = "kvm"
				switch ms[i].Name {
				case "one":
					ms[i].CPUModel = "host"
				case "two":
					ms[i].CPUModel = "qemu64"
				}
			}
			return fn(ms)
		})
	}
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	b, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	cpu, err := readHostCPU()
	if err != nil {
		t.Fatal(err)
	}
	if b.Machines["one"].HostCPU != cpu || b.Machines["two"].HostCPU != "" || b.Machines["three"].HostCPU != cpu {
		t.Fatal("wrong CPU metadata")
	}
	m := b.Machines["one"]
	m.HostCPU = "different CPU"
	b.Machines["one"] = m
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "bundle.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	// A mismatched member must stop the entire restore before touching the store.
	err = (Service{}).Restore(t.Context(), path)
	want := "Snapshot restore failed: host CPU mismatch\n  Expected CPU: different CPU\n  Current CPU: " + cpu + "\n  hint: Restoring host-passthrough snapshots requires a matching CPU."
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

type autoRuntime struct {
	*testRuntime
	queryErr error
}

func (r autoRuntime) KVMEnabled(_ context.Context, m domain.Machine) (bool, error) {
	return m.Name != "two", r.queryErr
}

func TestHostCPUAutoCapture(t *testing.T) {
	s, path, r := fixture(t)
	s.Runtime = autoRuntime{testRuntime: r}
	freeze := s.WithFrozen
	s.WithFrozen = func(ctx context.Context, ids []string, fn func([]domain.Machine) error) error {
		return freeze(ctx, ids, func(ms []domain.Machine) error {
			for i := range ms {
				ms[i].Runtime.Accelerator = "auto"
				if ms[i].Name == "three" {
					ms[i].CPUModel = "host,sve=off"
				}
			}
			return fn(ms)
		})
	}
	if err := s.Freeze(t.Context(), "cluster", path); err != nil {
		t.Fatal(err)
	}
	b, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for name, m := range b.Machines {
		if m.Accelerator != "auto" || (m.HostCPU != "") != (name != "two") {
			t.Fatalf("%s: policy=%s identity=%q", name, m.Accelerator, m.HostCPU)
		}
		err := checkHostCPUs(t.Context(), Bundle{Machines: map[string]Machine{name: m}}, func() (string, error) { return "different", nil })
		if (err != nil) != (name != "two") {
			t.Fatalf("%s: mismatch check: %v", name, err)
		}
	}
}

func TestHostCPUAutoQueryFailure(t *testing.T) {
	queryErr := errors.New("accelerator unavailable")
	s := Service{Runtime: autoRuntime{queryErr: queryErr}}
	m := domain.Machine{Name: "vm", Runtime: &domain.Runtime{Accelerator: "auto"}}
	err := s.captureMachines(t.Context(), "cluster", t.TempDir(), &Bundle{}, []domain.Machine{m}, nil)
	if !errors.Is(err, queryErr) {
		t.Fatalf("capture ignored accelerator failure: %v", err)
	}
}
