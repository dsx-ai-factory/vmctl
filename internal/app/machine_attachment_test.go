// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestMachineNetworkAttachResolvesAndNormalizesIntent(t *testing.T) {
	var actions []string
	var received domain.MachineNIC
	service := NewMachineService(MachineServiceConfig{
		Reconcile: func(context.Context) error {
			actions = append(actions, "reconcile")
			return nil
		},
		ResolveNetwork: func(_ context.Context, target string) (domain.Network, error) {
			actions = append(actions, "resolve network "+target)
			return domain.Network{ID: "network-id", Name: "data"}, nil
		},
		ResolveMachine: func(_ context.Context, target string) (domain.Machine, error) {
			actions = append(actions, "resolve machine "+target)
			return domain.Machine{ID: "machine-id", Name: "node"}, nil
		},
		AttachNetworkResolved: func(ctx context.Context, target string, nic domain.MachineNIC) (domain.Machine, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("attach context has no deadline")
			}
			actions = append(actions, "attach "+target)
			received = nic
			return domain.Machine{ID: target, Name: "node", NICs: []domain.MachineNIC{nic}}, nil
		},
	})
	response, err := service.AttachNetwork(t.Context(), AttachMachineNetworkRequest{
		Network: "data", Target: "node", IP: "10.81.0.11/24", MAC: "02-00-00-00-80-11",
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Machine.ID != "machine-id" || received.NetworkID != "network-id" || received.IP != "10.81.0.11/24" || received.MAC != "02:00:00:00:80:11" {
		t.Fatalf("response/NIC = %#v/%#v", response, received)
	}
	wantActions := []string{"reconcile", "resolve network data", "resolve machine node", "attach machine-id"}
	if !reflect.DeepEqual(actions, wantActions) {
		t.Fatalf("actions = %#v, want %#v", actions, wantActions)
	}
}

func TestMachineNetworkDetachSeparatesConfirmationCheckFromMutation(t *testing.T) {
	var actions []string
	service := NewMachineService(MachineServiceConfig{
		Reconcile: func(context.Context) error {
			actions = append(actions, "reconcile")
			return nil
		},
		ResolveNetwork: func(_ context.Context, target string) (domain.Network, error) {
			actions = append(actions, "resolve network "+target)
			return domain.Network{ID: "network-id", Name: "data"}, nil
		},
		ResolveMachine: func(_ context.Context, target string) (domain.Machine, error) {
			actions = append(actions, "resolve machine "+target)
			return domain.Machine{ID: "machine-id", Name: "node"}, nil
		},
		DetachRequiresRestart: func(_ context.Context, machineID, networkID string) (bool, error) {
			actions = append(actions, "check "+machineID+" "+networkID)
			return true, nil
		},
		DetachNetworkResolved: func(ctx context.Context, target, networkID string, force bool) (domain.Machine, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("detach context has no deadline")
			}
			if !force {
				t.Fatal("detach did not receive force confirmation")
			}
			actions = append(actions, "detach "+target+" "+networkID)
			return domain.Machine{ID: "machine-id", Name: "node"}, nil
		},
	})
	check, err := service.CheckDetachNetwork(t.Context(), CheckMachineNetworkDetachRequest{Network: "data", Target: "node"})
	if err != nil {
		t.Fatal(err)
	}
	if !check.RequiresRestart || check.Network.Name != "data" || check.Machine.Name != "node" {
		t.Fatalf("check response = %#v", check)
	}
	if _, err := service.DetachNetwork(t.Context(), DetachMachineNetworkRequest{Network: "data", Target: "node", Force: true}); err != nil {
		t.Fatal(err)
	}
	wantActions := []string{
		"reconcile", "resolve network data", "resolve machine node", "check machine-id network-id",
		"reconcile", "resolve network data", "detach node network-id",
	}
	if !reflect.DeepEqual(actions, wantActions) {
		t.Fatalf("actions = %#v, want %#v", actions, wantActions)
	}
}
