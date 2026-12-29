// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/app"
	qemubackend "github.com/NVIDIA/vmctl/internal/backend/qemu"
	qemudry "github.com/NVIDIA/vmctl/internal/clients/qemu/dryrun"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/internal/vmd"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

// Exercise dispatch, the real socket and the same typed operations used by
// the BMC. Use the real store and lifecycle with the dry-run QEMU client.
func TestEquipmentBridgeDaemonCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "b.sock")
	config := vmdconfig.Default()
	stores := state.NewSharedStores()
	store, release, err := stores.Open(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(release(), stores.Close()); err != nil {
			t.Error(err)
		}
	})
	m := domain.Machine{ID: "exact-id", Name: "box", State: domain.MachineStopped,
		DiskPath: filepath.Join(dir, "box.qcow2"), Arch: "x86_64", CPUs: 2, MemoryMiB: 1024}
	if err := store.Add(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	factory := app.NewRuntimeFactory(app.RuntimeDependencies{
		OpenStore: stores.Open, Backend: qemubackend.NewWithClient(qemudry.New(t.TempDir())),
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	var stderr bytes.Buffer
	go func() {
		status, err := RunDaemonCommand(ctx, factory, vmd.CommandInvocation{
			Arguments: []string{"machine", "equipment-bridge", "--socket", socket, "--device", "card-4", "box"},
			Directory: dir, StateDir: dir, Configuration: config,
			Stdin: bytes.NewReader(nil), Stdout: &bytes.Buffer{}, Stderr: &stderr,
		})
		if status != 0 || err != nil {
			done <- fmt.Errorf("exit %d, error %v, stderr %s", status, err, stderr.String())
			return
		}
		done <- nil
	}()
	deadline := time.Now().Add(30 * time.Second)
	var conn net.Conn
	for {
		select {
		case err := <-done:
			t.Fatalf("listener exited early: %v", err)
		default:
		}
		c, err := net.DialTimeout("unix", socket, time.Second)
		if err == nil {
			conn = c
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(conn)
	lastBoot := ""
	for i, command := range []int{11, 7, 3, 8, 11, 10} {
		if _, err := fmt.Fprintf(conn, `{"v":1,"id":%d,"source":"test","op":"mutate","path":"board.card-4.card.ctrl_bank.COMMAND","value":%d}`+"\n", i, command); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			ID    int
			OK    bool
			Error any
		}
		if err := decoder.Decode(&reply); err != nil || !reply.OK || reply.ID != i {
			t.Fatalf("command %d: %+v, %v", command, reply, err)
		}
		saved, err := store.MachineByID(t.Context(), m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if command == 8 || command == 10 {
			if saved.State != domain.MachineStopped || saved.Runtime != nil {
				t.Fatalf("command %d left machine %s", command, saved.State)
			}
		} else {
			if saved.State != domain.MachineRunning || saved.Runtime == nil || saved.Runtime.BootID == "" || saved.Runtime.BootID == lastBoot {
				t.Fatalf("command %d did not produce a new running boot", command)
			}
			lastBoot = saved.Runtime.BootID
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("command did not stop")
	}
}
