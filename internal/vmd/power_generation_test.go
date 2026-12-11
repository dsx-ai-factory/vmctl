// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package vmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
)

func requestPowerGeneration(t *testing.T, service *PowerService, cid uint32, request string) (powerResponse, string, error) {
	t.Helper()
	connection := &memoryPowerConnection{input: bytes.NewReader([]byte(request)), cid: cid}
	handleErr := service.handle(t.Context(), connection)
	raw := connection.output.String()
	var response powerResponse
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatalf("response %q: %v", raw, err)
	}
	return response, raw, handleErr
}

// A BMC reads the count of its own bound target, and nothing else: the
// request names no machine, and the daemon derives the target from the
// calling guest's binding.
func TestPowerServiceReportsTheBoundTargetsPowerGeneration(t *testing.T) {
	const request = `{"version":1,"operation":"power_generation"}`
	directory := t.TempDir()
	store := state.MustNew(directory)
	for _, machine := range []domain.Machine{
		{ID: "bmc-id", Name: "bmc", VsockCID: 88, State: domain.MachineRunning},
		{ID: "target-id", Name: "target", State: domain.MachineStopped},
		{ID: "other-bmc-id", Name: "other-bmc", VsockCID: 89, State: domain.MachineRunning},
		{ID: "other-target-id", Name: "other-target", State: domain.MachineStopped},
		{ID: "unbound-id", Name: "unbound", VsockCID: 90, State: domain.MachineRunning},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	for bmc, target := range map[string]string{"bmc-id": "target-id", "other-bmc-id": "other-target-id"} {
		if err := store.ConfigurePowerBinding(t.Context(), bmc, target, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	newService := func() *PowerService {
		return &PowerService{Deadline: time.Second, Broker: &PowerBroker{
			Registry: fixedStateRegistry{directories: []string{directory}},
			Executor: &recordingPowerExecutor{},
		}}
	}
	service := newService()
	read := func(service *PowerService, cid uint32) (string, int64) {
		t.Helper()
		response, raw, err := requestPowerGeneration(t, service, cid, request)
		if err != nil || response.Error != "" || response.Version != powerGenerationProtocolVersion || response.PowerGeneration == nil {
			t.Fatalf("response = %s, %v", raw, err)
		}
		return response.PowerState, *response.PowerGeneration
	}
	// Zero is a value, not an absent field.
	if _, raw, err := requestPowerGeneration(t, service, 88, request); err != nil || !strings.Contains(raw, `"power_generation":0`) || !strings.Contains(raw, `"power_state":"off"`) {
		t.Fatalf("initial response = %s, %v", raw, err)
	}
	previous := int64(0)
	steps := []struct {
		name      string
		update    func(*domain.Machine) error
		wantState string
		advances  bool
	}{
		{"a launch is prepared", func(m *domain.Machine) error {
			m.Runtime = &domain.Runtime{Generation: "first", Phase: domain.RuntimePrepared, Accelerator: "tcg"}
			return nil
		}, "unknown", true},
		{"the target runs", func(m *domain.Machine) error {
			m.Runtime.Phase, m.State = domain.RuntimeRunning, domain.MachineRunning
			return nil
		}, "on", true},
		{"a setting changes", func(m *domain.Machine) error { m.SSHUser = "other"; return nil }, "on", false},
		{"the target is being stopped", func(m *domain.Machine) error {
			m.Runtime.Phase = domain.RuntimeCleaning
			return nil
		}, "on", true},
		{"the target is off", func(m *domain.Machine) error {
			m.Runtime, m.State = nil, domain.MachineStopped
			return nil
		}, "off", true},
	}
	for _, step := range steps {
		if _, err := store.Update(t.Context(), "target-id", step.update); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		powerState, generation := read(service, 88)
		if powerState != step.wantState || step.advances != (generation > previous) || generation < previous {
			t.Fatalf("%s: state %q generation %d (was %d), want state %q advance=%v", step.name, powerState, generation, previous, step.wantState, step.advances)
		}
		previous = generation
	}
	// Another BMC's target was never touched, and that BMC cannot read this one.
	if powerState, generation := read(service, 89); powerState != "off" || generation != 0 {
		t.Fatalf("other BMC read state %q generation %d, want its own untouched target", powerState, generation)
	}
	// A guest with no power binding learns nothing.
	response, raw, err := requestPowerGeneration(t, service, 90, request)
	if err == nil || response.Error != "BMC peer is not authorized to control a machine" || response.PowerGeneration != nil || response.PowerState != "" {
		t.Fatalf("unbound peer response = %s, %v", raw, err)
	}
	// A new daemon serving the same state reports the same count.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if powerState, generation := read(newService(), 88); powerState != "off" || generation != previous {
		t.Fatalf("after restart: state %q generation %d, want off and %d", powerState, generation, previous)
	}
}

func TestPowerServiceRejectsMalformedPowerGenerationRequests(t *testing.T) {
	for _, test := range []struct {
		name    string
		request string
		broker  PowerRequestBroker
		want    string
	}{
		{"missing version", `{"operation":"power_generation"}`, &queryingPowerBroker{}, "BMC power generation request is invalid"},
		{"unexpected action", `{"version":1,"operation":"power_generation","action":"On"}`, &queryingPowerBroker{}, "BMC power generation request is invalid"},
		{"unexpected operation ID", `{"version":1,"operation":"power_generation","operation_id":"other"}`, &queryingPowerBroker{}, "BMC power generation request is invalid"},
		{"a target chosen by the guest", `{"version":1,"operation":"power_generation","target":"other"}`, &queryingPowerBroker{}, "invalid BMC power request"},
		{"broker without the count", `{"version":1,"operation":"power_generation"}`, fixedPowerBroker{}, "BMC power generation is not supported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &PowerService{Broker: test.broker, Deadline: time.Second}
			response, raw, _ := requestPowerGeneration(t, service, 88, test.request)
			if response.Error != test.want || response.PowerGeneration != nil {
				t.Fatalf("response = %s, want error %q", raw, test.want)
			}
		})
	}
}
