// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/lifecycle"
)

func TestMachineStartOwnsReconciliationAndStartOptions(t *testing.T) {
	var actions []string
	service := NewMachineService(MachineServiceConfig{
		Reconcile: func(context.Context) error {
			actions = append(actions, "reconcile")
			return nil
		},
		StartResolved: func(_ context.Context, target string, options ...backend.StartOptions) (domain.Machine, error) {
			actions = append(actions, "start "+target)
			if len(options) != 1 || !options[0].WaitForCloudInit {
				t.Fatalf("start options = %#v", options)
			}
			return domain.Machine{ID: "machine-id", Name: target}, nil
		},
	})
	response, err := service.Start(t.Context(), StartMachineRequest{Target: "node", WaitForCloudInit: true})
	if err != nil {
		t.Fatal(err)
	}
	if response.Machine.ID != "machine-id" || !reflect.DeepEqual(actions, []string{"reconcile", "start node"}) {
		t.Fatalf("response/actions = %#v %#v", response, actions)
	}
}

func TestMachineDestroyReturnsCompletedPrefix(t *testing.T) {
	cause := errors.New("simulated second destroy failure")
	service := NewMachineService(MachineServiceConfig{
		DestroyResolved: func(_ context.Context, request lifecycle.DestructionRequest) (domain.Machine, error) {
			if request.Target == "second" {
				return domain.Machine{}, cause
			}
			if !request.Force || !request.RemovePublications {
				t.Fatalf("destroy request = %#v", request)
			}
			return domain.Machine{ID: request.Target + "-id", Name: request.Target}, nil
		},
	})
	response, err := service.Destroy(t.Context(), DestroyMachinesRequest{Targets: []string{"first", "second"}, Force: true})
	if !errors.Is(err, cause) {
		t.Fatalf("Destroy() error = %v, want %v", err, cause)
	}
	if len(response.Machines) != 1 || response.Machines[0].ID != "first-id" {
		t.Fatalf("Destroy() response = %#v", response)
	}
}
