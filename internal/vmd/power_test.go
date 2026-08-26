// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	clientvsock "github.com/nvidia-dev/vmctl/internal/clients/vsock"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type fixedStateRegistry struct{ directories []string }

func (r fixedStateRegistry) Register(context.Context, string) error { return nil }
func (r fixedStateRegistry) Directories() ([]string, error) {
	return append([]string(nil), r.directories...), nil
}

type recordingPowerExecutor struct {
	machines map[string]domain.Machine
	actions  []string
}

func (e *recordingPowerExecutor) Inspect(_ context.Context, _, target string) (domain.Machine, error) {
	return e.machines[target], nil
}

func (e *recordingPowerExecutor) Apply(_ context.Context, _, target, action string) error {
	e.actions = append(e.actions, target+":"+action)
	return nil
}

func TestPowerBrokerAuthenticatesPeerCIDAndAppliesForceRestart(t *testing.T) {
	directory := t.TempDir()
	store := state.MustNew(directory)
	bmc := domain.Machine{ID: "bmc-id", Name: "bmc", VsockCID: 88, State: domain.MachineRunning}
	target := domain.Machine{ID: "target-id", Name: "target", State: domain.MachineRunning}
	if err := store.Add(t.Context(), bmc); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigurePowerBinding(t.Context(), bmc.ID, target.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	executor := &recordingPowerExecutor{machines: map[string]domain.Machine{bmc.ID: bmc, target.ID: target}}
	broker := &PowerBroker{Registry: fixedStateRegistry{directories: []string{directory}}, Executor: executor}
	stateValue, err := broker.State(t.Context(), 88)
	if err != nil || stateValue != "on" {
		t.Fatalf("State = %q, %v", stateValue, err)
	}
	stateValue, err = broker.Apply(t.Context(), 88, "ForceRestart")
	if err != nil || stateValue != "on" {
		t.Fatalf("Apply = %q, %v", stateValue, err)
	}
	if len(executor.actions) != 1 || executor.actions[0] != "target-id:ForceRestart" {
		t.Fatalf("actions = %#v", executor.actions)
	}
	if _, err := broker.State(t.Context(), 89); err == nil {
		t.Fatal("unauthorized peer CID was accepted")
	}
}

type memoryPowerConnection struct {
	mu     sync.Mutex
	input  *bytes.Reader
	output bytes.Buffer
	cid    uint32
}

var _ clientvsock.Conn = (*memoryPowerConnection)(nil)

func (c *memoryPowerConnection) Read(payload []byte) (int, error) { return c.input.Read(payload) }
func (c *memoryPowerConnection) Write(payload []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.output.Write(payload)
}
func (*memoryPowerConnection) Close() error                { return nil }
func (*memoryPowerConnection) SetDeadline(time.Time) error { return nil }
func (c *memoryPowerConnection) PeerCID() uint32           { return c.cid }

type fixedPowerBroker struct{}

func (fixedPowerBroker) State(context.Context, uint32) (string, error) { return "off", nil }
func (fixedPowerBroker) Apply(context.Context, uint32, string) (string, error) {
	return "on", nil
}

func TestPowerServiceMatchesBMCMockJSONContract(t *testing.T) {
	request, err := json.Marshal(powerRequest{Operation: "apply", Action: "On"})
	if err != nil {
		t.Fatal(err)
	}
	connection := &memoryPowerConnection{input: bytes.NewReader(request), cid: 71}
	service := &PowerService{Broker: fixedPowerBroker{}, Deadline: time.Second}
	if err := service.handle(t.Context(), connection); err != nil {
		t.Fatal(err)
	}
	var response powerResponse
	if err := json.Unmarshal(connection.output.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.PowerState != "on" || response.Error != "" {
		t.Fatalf("response = %#v", response)
	}
}
