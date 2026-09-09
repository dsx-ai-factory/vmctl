// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/acceleration"
	clientvsock "github.com/nvidia-dev/vmctl/internal/clients/vsock"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

type fixedStateRegistry struct {
	directories   []string
	configuration vmdconfig.VMDConfig
}

func (r fixedStateRegistry) Register(context.Context, string, vmdconfig.VMDConfig) error { return nil }
func (r fixedStateRegistry) Directories() ([]string, error) {
	return append([]string(nil), r.directories...), nil
}
func (r fixedStateRegistry) Configuration(string) (vmdconfig.VMDConfig, error) {
	if r.configuration == (vmdconfig.VMDConfig{}) {
		return vmdconfig.Default(), nil
	}
	return r.configuration, nil
}

type recordingPowerExecutor struct {
	machines map[string]domain.Machine
	actions  []string
}

func (e *recordingPowerExecutor) Inspect(_ context.Context, _, target string, _ vmdconfig.VMDConfig) (domain.Machine, error) {
	return e.machines[target], nil
}

func (e *recordingPowerExecutor) Apply(_ context.Context, _, target, action string, _ vmdconfig.VMDConfig) error {
	e.actions = append(e.actions, target+":"+action)
	return nil
}

func TestPowerBrokerAuthenticatesPeerCIDAndCommitsForceRestart(t *testing.T) {
	directory := t.TempDir()
	store := state.MustNew(directory)
	bmc := domain.Machine{ID: "bmc-id", Name: "bmc", VsockCID: 88, State: domain.MachineRunning}
	target := domain.Machine{
		ID: "target-id", Name: "target", State: domain.MachineRunning,
		Runtime: &domain.Runtime{Generation: "original", Phase: domain.RuntimeRunning, Accelerator: acceleration.TCG},
	}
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
	type reconcileRequest struct {
		directory string
		config    vmdconfig.VMDConfig
		machineID string
	}
	var requested []reconcileRequest
	broker := &PowerBroker{
		Registry: fixedStateRegistry{directories: []string{directory}}, Executor: executor,
		RequestReconcile: func(directory string, config vmdconfig.VMDConfig, machineID string) {
			requested = append(requested, reconcileRequest{directory: directory, config: config, machineID: machineID})
		},
	}
	stateValue, err := broker.State(t.Context(), 88)
	if err != nil || stateValue != "on" {
		t.Fatalf("State = %q, %v", stateValue, err)
	}
	requestReconcile := broker.RequestReconcile
	broker.RequestReconcile = nil
	if _, err := broker.Apply(t.Context(), 88, "ForceRestart"); err == nil || err.Error() != "BMC power restart reconciliation is unavailable" {
		t.Fatalf("Apply without background reconciliation error = %q", err)
	}
	broker.RequestReconcile = requestReconcile
	stateValue, err = broker.Apply(t.Context(), 88, "ForceRestart")
	if err != nil || stateValue != "on" {
		t.Fatalf("Apply = %q, %v", stateValue, err)
	}
	if len(executor.actions) != 0 {
		t.Fatalf("committed restart executed synchronously: actions = %#v", executor.actions)
	}
	wantRequest := []reconcileRequest{{directory: directory, config: vmdconfig.Default(), machineID: target.ID}}
	if !reflect.DeepEqual(requested, wantRequest) {
		t.Fatalf("reconciliation requests = %#v, want %#v", requested, wantRequest)
	}
	bootDevice, err := broker.BootDevice(t.Context(), 88)
	if err != nil || bootDevice != "disk" {
		t.Fatalf("BootDevice = %q, %v", bootDevice, err)
	}
	bootDevice, err = broker.SetBootDevice(t.Context(), 88, "network")
	if err != nil || bootDevice != "network" {
		t.Fatalf("SetBootDevice = %q, %v", bootDevice, err)
	}
	bootDevice, err = broker.BootDevice(t.Context(), 88)
	if err != nil || bootDevice != "network" {
		t.Fatalf("BootDevice after set = %q, %v", bootDevice, err)
	}
	stored := state.MustNew(directory)
	defer func() {
		if closeErr := stored.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	armed, err := stored.Resolve(t.Context(), target.ID)
	if err != nil || !armed.PendingBootOnceNetwork || armed.Restart == nil || !armed.Restart.Force ||
		armed.Restart.Accelerator != acceleration.TCG || armed.Runtime == nil ||
		armed.Runtime.Generation != target.Runtime.Generation {
		t.Fatalf("stored target = %#v, %v", armed, err)
	}
	bootDevice, err = broker.SetBootDevice(t.Context(), 88, "disk")
	if err != nil || bootDevice != "disk" {
		t.Fatalf("SetBootDevice disk = %q, %v", bootDevice, err)
	}
	disarmed, err := stored.Resolve(t.Context(), target.ID)
	if err != nil || disarmed.PendingBootOnceNetwork {
		t.Fatalf("disarmed target = %#v, %v", disarmed, err)
	}
	if _, err := broker.State(t.Context(), 89); err == nil {
		t.Fatal("unauthorized peer CID was accepted")
	}
}

func TestMachinePowerStateDoesNotReportUnresolvedRuntimeAsOff(t *testing.T) {
	machine := domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineStopped, Runtime: &domain.Runtime{Generation: "runtime-generation", Phase: domain.RuntimeLaunching}}
	state, err := machinePowerState(machine)
	if state != "" || err == nil || !strings.Contains(err.Error(), "runtime is being recovered") {
		t.Fatalf("machinePowerState() = %q, %v; want unavailable recovery state", state, err)
	}
}

func TestPowerBrokerBootDeviceWaitsForMachineOperationClaim(t *testing.T) {
	directory := t.TempDir()
	store := state.MustNew(directory)
	bmc := domain.Machine{ID: "bmc-id", Name: "bmc", VsockCID: 88, State: domain.MachineRunning}
	target := domain.Machine{ID: "target-id", Name: "target", State: domain.MachineStopped}
	if err := store.Add(t.Context(), bmc); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigurePowerBinding(t.Context(), bmc.ID, target.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	release, err := store.ClaimMachineOperation(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if releaseErr := release(); releaseErr != nil {
			t.Error(releaseErr)
		}
		if closeErr := store.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	config := vmdconfig.Default()
	config.PowerRequestTimeout = 20 * time.Millisecond
	broker := &PowerBroker{
		Registry: fixedStateRegistry{directories: []string{directory}, configuration: config},
		Executor: &recordingPowerExecutor{machines: map[string]domain.Machine{bmc.ID: bmc, target.ID: target}},
	}
	if _, err := broker.SetBootDevice(t.Context(), bmc.VsockCID, "network"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SetBootDevice() error = %v, want operation claim timeout", err)
	}
	saved, err := store.Resolve(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.PendingBootOnceNetwork {
		t.Fatal("timed-out boot-device request changed target state")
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
func (fixedPowerBroker) BootDevice(context.Context, uint32) (string, error) { return "disk", nil }
func (fixedPowerBroker) SetBootDevice(_ context.Context, _ uint32, device string) (string, error) {
	return device, nil
}

type failingPowerBroker struct{ err error }

func (b failingPowerBroker) State(context.Context, uint32) (string, error) { return "", b.err }
func (b failingPowerBroker) Apply(context.Context, uint32, string) (string, error) {
	return "", b.err
}
func (b failingPowerBroker) BootDevice(context.Context, uint32) (string, error) { return "", b.err }
func (b failingPowerBroker) SetBootDevice(context.Context, uint32, string) (string, error) {
	return "", b.err
}

type signalingPowerBroker struct{ called chan struct{} }

func (b signalingPowerBroker) State(context.Context, uint32) (string, error) {
	close(b.called)
	return "off", nil
}
func (b signalingPowerBroker) Apply(context.Context, uint32, string) (string, error) {
	return "", errors.New("unexpected Apply call")
}
func (b signalingPowerBroker) BootDevice(context.Context, uint32) (string, error) {
	return "", errors.New("unexpected BootDevice call")
}
func (b signalingPowerBroker) SetBootDevice(context.Context, uint32, string) (string, error) {
	return "", errors.New("unexpected SetBootDevice call")
}

func TestPowerServiceRoutesAuthenticatedBootDeviceRequest(t *testing.T) {
	request, err := json.Marshal(powerRequest{Operation: "set_boot_device", BootDevice: "network"})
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
	if response.BootDevice != "network" || response.Error != "" {
		t.Fatalf("response = %#v", response)
	}
}

func TestPowerServiceWaitsForStateRemovalLock(t *testing.T) {
	request, err := json.Marshal(powerRequest{Operation: "state"})
	if err != nil {
		t.Fatal(err)
	}
	connection := &memoryPowerConnection{input: bytes.NewReader(request), cid: 71}
	called := make(chan struct{})
	var stateMu stateAccess
	if err := stateMu.Lock(t.Context()); err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			stateMu.Unlock()
		}
	}()
	service := &PowerService{Broker: signalingPowerBroker{called: called}, Deadline: time.Second, stateMu: &stateMu}
	done := make(chan error, 1)
	go func() { done <- service.handle(t.Context(), connection) }()
	select {
	case <-called:
		t.Fatal("BMC state access started while state removal lock was held")
	case <-time.After(50 * time.Millisecond):
	}
	stateMu.Unlock()
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("BMC state access did not resume after state removal lock was released")
	}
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

func TestPowerServiceReturnsBrokerFailureForDaemonLoggingAfterSafeResponse(t *testing.T) {
	cause := &diagnostic.Error{
		Code: diagnostic.CodeTimeout, Summary: "BMC power operation timed out",
		Fields: []diagnostic.Field{{Label: "configured timeout", Value: "20ms"}},
		Cause:  context.DeadlineExceeded,
	}
	request, err := json.Marshal(powerRequest{Operation: "state"})
	if err != nil {
		t.Fatal(err)
	}
	connection := &memoryPowerConnection{input: bytes.NewReader(request), cid: 71}
	service := &PowerService{Broker: failingPowerBroker{err: cause}, Deadline: time.Second}
	err = service.handle(t.Context(), connection)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("handle() error = %v, want broker failure retained for daemon logging", err)
	}
	var response powerResponse
	if decodeErr := json.Unmarshal(connection.output.Bytes(), &response); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if response.Error != cause.Summary {
		t.Fatalf("guest response error = %q, want safe summary %q", response.Error, cause.Summary)
	}
}

type timeoutPowerExecutor struct {
	bmc         domain.Machine
	target      domain.Machine
	targetCalls int
}

func (e *timeoutPowerExecutor) Inspect(ctx context.Context, _, target string, _ vmdconfig.VMDConfig) (domain.Machine, error) {
	if target == e.bmc.ID {
		return e.bmc, nil
	}
	e.targetCalls++
	if e.targetCalls == 1 {
		return e.target, nil
	}
	<-ctx.Done()
	return domain.Machine{}, ctx.Err()
}

func (*timeoutPowerExecutor) Apply(context.Context, string, string, string, vmdconfig.VMDConfig) error {
	return nil
}

func TestPowerBrokerUsesRegisteredPowerRequestTimeout(t *testing.T) {
	directory := t.TempDir()
	store := state.MustNew(directory)
	bmc := domain.Machine{ID: "bmc-id", Name: "bmc", VsockCID: 91, State: domain.MachineRunning}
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
	config := vmdconfig.Default()
	config.PowerRequestTimeout = 20 * time.Millisecond
	broker := &PowerBroker{
		Registry: fixedStateRegistry{directories: []string{directory}, configuration: config},
		Executor: &timeoutPowerExecutor{bmc: bmc, target: target},
	}
	_, err := broker.State(t.Context(), bmc.VsockCID)
	if err == nil {
		t.Fatal("State() error = nil, want timeout")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("State() error = %v, want deadline cause", err)
	}
	structured := diagnostic.Primary(err)
	if structured == nil || structured.Code != diagnostic.CodeTimeout || structured.Summary != "BMC power operation timed out" {
		t.Fatalf("State() diagnostic = %#v, want BMC timeout", structured)
	}
	want := "BMC power operation timed out\n" +
		"  configured timeout: 20ms\n" +
		"  system error: context deadline exceeded"
	if err.Error() != want {
		t.Fatalf("State() error = %q, want %q", err, want)
	}
}

func TestPowerBrokerTargetLockAcquisitionObservesCancellation(t *testing.T) {
	broker := &PowerBroker{}
	release, err := broker.acquireTarget(t.Context(), "target-id")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := broker.acquireTarget(ctx, "target-id"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquireTarget() error = %v, want deadline exceeded", err)
	}
}

type recordingCommandRunner struct {
	invocation CommandInvocation
}

func (r *recordingCommandRunner) Run(_ context.Context, invocation CommandInvocation) (int, error) {
	r.invocation = invocation
	payload, err := json.Marshal(domain.Machine{ID: "target-id", Name: "target", State: domain.MachineRunning})
	if err != nil {
		return 0, err
	}
	if _, err := invocation.Stdout.Write(payload); err != nil {
		return 0, err
	}
	return 0, nil
}

func TestPowerCommandExecutorPassesRequestToInProcessRunner(t *testing.T) {
	runner := &recordingCommandRunner{}
	config := vmdconfig.Default()
	config.DatabaseLockTimeout = 47 * time.Second
	directory := t.TempDir()
	executor := &PowerCommandExecutor{RunCommand: runner.Run}
	machine, err := executor.Inspect(t.Context(), directory, "target-id", config)
	if err != nil {
		t.Fatal(err)
	}
	if machine.ID != "target-id" {
		t.Fatalf("machine = %#v, want target-id", machine)
	}
	if runner.invocation.StateDir != directory || runner.invocation.Directory != directory {
		t.Fatalf("runner directories = state %q, working %q; want %q", runner.invocation.StateDir, runner.invocation.Directory, directory)
	}
	if runner.invocation.Configuration != config {
		t.Fatalf("runner configuration = %#v, want %#v", runner.invocation.Configuration, config)
	}
	wantArguments := []string{"--state-dir", directory, "inspect", "target-id"}
	if strings.Join(runner.invocation.Arguments, "\x00") != strings.Join(wantArguments, "\x00") {
		t.Fatalf("runner arguments = %#v, want %#v", runner.invocation.Arguments, wantArguments)
	}
}
