// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package vmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

// boundMediaService serves BMC CID 88, bound to a target, with config as its
// state directory's registered configuration.
func boundMediaService(t *testing.T, config vmdconfig.VMDConfig) *MediaService {
	t.Helper()
	directory := t.TempDir()
	store := state.MustNew(directory)
	target := domain.Machine{ID: "target", Name: "target", State: domain.MachineRunning}
	bmc := domain.Machine{ID: "bmc", Name: "bmc", VsockCID: 88, State: domain.MachineRunning}
	for _, machine := range []domain.Machine{target, bmc} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ConfigurePowerBinding(t.Context(), bmc.ID, target.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	registry := fixedStateRegistry{directories: []string{directory}, configuration: config}
	broker := &MediaBroker{Power: &PowerBroker{Registry: registry, Executor: &recordingPowerExecutor{machines: map[string]domain.Machine{target.ID: target, bmc.ID: bmc}}}}
	return &MediaService{Broker: broker, Deadline: time.Second, UploadDeadline: time.Second}
}

func exchangeMedia(t *testing.T, service *MediaService, header string) (mediaResponse, error) {
	t.Helper()
	connection := &memoryPowerConnection{input: bytes.NewReader([]byte(header + "\n")), cid: 88}
	err := service.handle(t.Context(), connection)
	var response mediaResponse
	if decodeErr := json.Unmarshal(connection.output.Bytes(), &response); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	return response, err
}

func TestDescribeReportsTheRegisteredMediaLimits(t *testing.T) {
	configured := vmdconfig.Default()
	configured.VirtualMediaMaxUploadMiB = 8192
	configured.VirtualMediaImportTimeout = 3 * time.Minute
	subMillisecond := vmdconfig.Default()
	subMillisecond.VirtualMediaImportTimeout = 500 * time.Microsecond
	for _, tc := range []struct {
		config vmdconfig.VMDConfig
		want   mediaEndpoint
	}{
		{config: vmdconfig.Default(), want: mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 4 << 30, ImportTimeoutMS: 30000}},
		{config: configured, want: mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 8 << 30, ImportTimeoutMS: 180000}},
		{config: subMillisecond, want: mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 4 << 30, ImportTimeoutMS: 1}},
	} {
		response, err := exchangeMedia(t, boundMediaService(t, tc.config), `{"version":1,"operation":"describe"}`)
		if err != nil || response.Endpoint == nil || *response.Endpoint != tc.want {
			t.Fatalf("describe = %+v, %v; want %+v", response.Endpoint, err, tc.want)
		}
	}
	response, err := exchangeMedia(t, boundMediaService(t, vmdconfig.Default()), `{"version":1,"operation":"describe","size_bytes":1}`)
	if err == nil || response.Error != "BMC virtual media describe request must not include media fields" {
		t.Fatalf("describe with media fields = %q, %v", response.Error, err)
	}
}

func TestCreateRefusalNamesTheConfiguredLimit(t *testing.T) {
	const installer = 4558815232 // 4.25 GiB
	if err := validateMediaRequest(mediaRequest{Version: 1, Operation: "create", SizeBytes: installer, SHA256: strings.Repeat("a", 64)}); err != nil {
		t.Fatalf("protocol validation refused a 4.25 GiB upload: %v", err)
	}
	configured := vmdconfig.Default()
	configured.VirtualMediaMaxUploadMiB = 8192
	for _, tc := range []struct {
		config  vmdconfig.VMDConfig
		size    int64
		maximum int64
	}{
		{config: vmdconfig.Default(), size: installer, maximum: 4 << 30},
		{config: configured, size: 8<<30 + 1, maximum: 8 << 30},
	} {
		header := fmt.Sprintf(`{"version":1,"operation":"create","size_bytes":%d,"sha256":"%s"}`, tc.size, strings.Repeat("a", 64))
		response, err := exchangeMedia(t, boundMediaService(t, tc.config), header)
		summary := fmt.Sprintf("BMC virtual media upload exceeds the daemon's %d-byte limit (virtual-media.max-upload-mib)", tc.maximum)
		want := summary + fmt.Sprintf("\n  received size: %d bytes\n  setting: virtual-media.max-upload-mib\n  hint: raise virtual-media.max-upload-mib (at most 8192) in the project's .vm.cfg, then run a vm command for its state directory", tc.size)
		if response.Error != summary || err == nil || err.Error() != want {
			t.Fatalf("create of %d bytes = %q, %v; want %q", tc.size, response.Error, err, want)
		}
	}
}

func TestImportTimeoutMSRoundsUpToWholeMilliseconds(t *testing.T) {
	for budget, want := range map[time.Duration]int64{
		500 * time.Microsecond:                     1,
		time.Millisecond:                           1,
		time.Millisecond + time.Microsecond:        2,
		30 * time.Second:                           30000,
		vmdconfig.MaximumVirtualMediaImportTimeout: 1800000,
	} {
		if got := importTimeoutMS(budget); got != want {
			t.Fatalf("importTimeoutMS(%s) = %d, want %d", budget, got, want)
		}
	}
}
