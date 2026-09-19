// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type startCheckDisk struct {
	DiskCopier
	creationDisk
}

func TestMachineStartCheckCoversEveryLaunch(t *testing.T) {
	for _, operation := range []string{"create", "start", "restart", "recover restart"} {
		t.Run(operation, func(t *testing.T) {
			store := state.MustNew(t.TempDir())
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			var events []string
			disk := startCheckDisk{creationDisk: creationDisk{events: &events, path: "/unused/disk.qcow2"}}
			service := NewMachineService(store, disk, orderedBackend{events: &events}, orderedNetwork{events: &events})
			service.SetStartCheck(func(_ context.Context, m domain.Machine) error {
				if m.Name != "node" {
					t.Fatalf("checked wrong machine: %q", m.Name)
				}
				events = append(events, "check-version")
				return nil
			})
			machine := domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineStopped}
			var started domain.Machine
			var err error
			if operation == "create" {
				request := creationRequest(true)
				request.Machine.Env = nil
				request.Image.DiskPath = filepath.Join(t.TempDir(), "base.qcow2")
				if err := os.WriteFile(request.Image.DiskPath, []byte("test image"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := store.AddImage(t.Context(), *request.Image); err != nil {
					t.Fatal(err)
				}
				image, imageErr := store.ResolveImage(t.Context(), request.Image.Tag)
				if imageErr != nil {
					t.Fatal(imageErr)
				}
				request.Image = &image
				request.Machine.BackingImageHash = image.Hash
				started, err = service.Create(t.Context(), request)
			} else {
				if operation != "start" {
					machine.State = domain.MachineRunning
					machine.Runtime = &domain.Runtime{Generation: "original", Phase: domain.RuntimeRunning, QMPPath: "/qmp"}
				}
				if err := store.Add(t.Context(), machine); err != nil {
					t.Fatal(err)
				}
				switch operation {
				case "start":
					started, err = service.Start(t.Context(), machine.ID)
				case "restart":
					started, err = service.Restart(t.Context(), machine.ID, true)
				case "recover restart":
					if _, err := service.RequestRestart(t.Context(), machine.ID, true); err != nil {
						t.Fatal(err)
					}
					if len(events) != 0 {
						t.Fatal("request acceptance must not inspect or start QEMU")
					}
					started, err = service.ReconcileRestart(t.Context(), machine.ID)
				}
			}
			if err != nil || started.State != domain.MachineRunning {
				t.Fatalf("launch = %#v, error = %v", started, err)
			}
			want := []string{"check-version", "prepare-network", "start-runtime"}
			if operation == "create" {
				want = append([]string{"prepare-machine-disk"}, want...)
			} else if operation != "start" {
				want = append([]string{"kill-runtime", "release-network"}, want...)
			}
			if !reflect.DeepEqual(events, want) {
				t.Fatalf("launch order = %v, want %v", events, want)
			}
		})
	}
}

func TestMachineStartCheckFailurePreventsLaunch(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	machine := domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineStopped}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	var events []string
	service := NewMachineService(store, nil, orderedBackend{events: &events}, orderedNetwork{events: &events})
	cause := errors.New("version inspection failed")
	service.SetStartCheck(func(context.Context, domain.Machine) error { return cause })
	if _, err := service.Start(t.Context(), machine.ID); !errors.Is(err, cause) {
		t.Fatalf("start error = %v", err)
	}
	stored, err := store.Resolve(t.Context(), machine.ID)
	if err != nil || stored.State != domain.MachineStopped || stored.Runtime != nil || len(events) != 0 {
		t.Fatalf("failed check changed runtime: %#v, %v, %v", stored, events, err)
	}
}
