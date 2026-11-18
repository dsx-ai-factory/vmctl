// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package vmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/devicefs"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/pkg/device"
	"github.com/NVIDIA/vmctl/pkg/device/firmware"
)

func firmwareBoard(id, machine, port string) domain.VirtualDevice {
	return domain.VirtualDevice{ID: id, Name: id, Descriptor: device.Descriptor{Name: "bf4", Filesystem: true}, Parameters: map[string]string{"firmware_psid": "MT_0000001774"}, Ports: []domain.DevicePort{{Name: port, MachineID: machine}}}
}
func TestBoundFirmwareBoardIsolation(t *testing.T) {
	board := firmwareBoard("board", "target", "dpu")
	cx9 := firmwareBoard("nic", "target", "dpu")
	cx9.Descriptor.Name = "connectx9"
	other := firmwareBoard("other", "other-target", "dpu")
	selected, err := boundFirmwareBoard([]domain.VirtualDevice{cx9, other, board}, "target")
	if err != nil || selected.ID != board.ID {
		t.Fatalf("selected=%+v err=%v", selected, err)
	}
	for _, devices := range [][]domain.VirtualDevice{
		{cx9, other}, {firmwareBoard("host", "target", "host")},
		{board, firmwareBoard("second", "target", "dpu")},
	} {
		if _, err := boundFirmwareBoard(devices, "target"); err == nil {
			t.Fatalf("accepted ambiguous or absent authority: %+v", devices)
		}
	}
	board.Ports = append(board.Ports, domain.DevicePort{Name: "dpu-b", MachineID: "target"})
	if _, err := boundFirmwareBoard([]domain.VirtualDevice{board}, "target"); err != nil {
		t.Fatal(err)
	}
}

func TestFirmwareBridgeUsesBoundDeviceStore(t *testing.T) {
	directory := t.TempDir()
	store := state.MustNew(directory)
	board := firmwareBoard("board", "target", "dpu")
	if err := store.AddDevice(t.Context(), board); err != nil {
		t.Fatal(err)
	}
	target := domain.Machine{ID: "target", Name: "target", State: domain.MachineRunning, Devices: []domain.DeviceAttachment{{Name: "board", Source: "board", DeviceID: "board", Port: "dpu"}}}
	bmc := domain.Machine{ID: "bmc", Name: "bmc", VsockCID: 88, State: domain.MachineRunning}
	for _, m := range []domain.Machine{target, bmc} {
		if err := store.Add(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ConfigurePowerBinding(t.Context(), bmc.ID, target.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	path, err := devicefs.Path(directory, board.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	broker := &MediaBroker{Power: &PowerBroker{Registry: fixedStateRegistry{directories: []string{directory}}, Executor: &recordingPowerExecutor{machines: map[string]domain.Machine{target.ID: target, bmc.ID: bmc}}}}
	invoke := func(cid uint32, operation string, manifest *firmware.Manifest, digest string, payload []byte) (firmware.Snapshot, error) {
		req := mediaRequest{Version: 1, Operation: operation, Manifest: manifest, SHA256: digest}
		if manifest != nil {
			req.SizeBytes = manifest.Size
		}
		header, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		conn := &memoryPowerConnection{input: bytes.NewReader(append(append(header, '\n'), payload...)), cid: cid}
		err = (&MediaService{Broker: broker, Deadline: time.Second, UploadDeadline: time.Second}).handle(t.Context(), conn)
		var response mediaResponse
		if decodeErr := json.Unmarshal(conn.output.Bytes(), &response); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		if response.Firmware != nil {
			return *response.Firmware, err
		}
		return firmware.Snapshot{}, err
	}
	if _, err := invoke(99, "firmware-state", nil, "", nil); err == nil {
		t.Fatal("unauthorized CID accepted")
	}
	snapshot, err := invoke(88, "firmware-state", nil, "", nil)
	if err != nil || snapshot.Phase != "idle" {
		t.Fatalf("initial=%+v err=%v", snapshot, err)
	}
	payload := []byte("opaque modeled board firmware")
	hash := sha256.Sum256(payload)
	digest := hex.EncodeToString(hash[:])
	manifest := firmware.Manifest{PSID: board.Parameters["firmware_psid"], Version: "1.2.3", SHA256: digest, Size: int64(len(payload)), Components: []firmware.Component{{Name: "nic", Version: "1.2.3", SHA256: digest, Size: int64(len(payload))}}}
	if _, err := invoke(88, "firmware-stage", &manifest, "", payload[:3]); err == nil {
		t.Fatal("truncated payload accepted")
	}
	if _, err := invoke(88, "firmware-stage", &manifest, "", bytes.Repeat([]byte("x"), len(payload))); err == nil {
		t.Fatal("corrupt payload accepted")
	}
	if _, err := invoke(88, "firmware-stage", &manifest, "", payload); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(88, "firmware-activate", nil, digest, nil); err != nil {
		t.Fatal(err)
	}
	// A separate device-side handle observes the same durable flash selection.
	owner, err := devicefs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := owner.Close(); err != nil {
			t.Error(err)
		}
	}()
	grant, err := owner.FS()
	if err != nil {
		t.Fatal(err)
	}
	actual, err := (firmware.Store{FS: grant.(device.LockedFileSystem), PSID: manifest.PSID}).Read(t.Context(), true)
	if err != nil || actual.Active == nil || actual.Active.SHA256 != digest {
		t.Fatalf("device state=%+v err=%v", actual, err)
	}
}
