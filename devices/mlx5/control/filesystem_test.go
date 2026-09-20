// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

var errPersistence = errors.New("injected persistence failure")

type faultFilesystem struct {
	device.FileSystem
	at string
}

type faultFile struct {
	device.File
	at string
}

func (f *faultFilesystem) OpenFile(name string, flag int, mode fs.FileMode) (device.File, error) {
	if f.at == "open" {
		return nil, errPersistence
	}
	file, err := f.FileSystem.OpenFile(name, flag, mode)
	if err != nil {
		return nil, err
	}
	return &faultFile{File: file, at: f.at}, nil
}
func (f *faultFilesystem) Rename(old, next string) error {
	if f.at == "rename" {
		return errPersistence
	}
	return f.FileSystem.Rename(old, next)
}
func (f *faultFilesystem) Sync(name string) error {
	if f.at == "directory sync" {
		return errPersistence
	}
	return f.FileSystem.Sync(name)
}
func (f *faultFile) Write(data []byte) (int, error) {
	if f.at == "write" {
		return 0, errPersistence
	}
	if f.at == "short write" {
		return f.File.Write(data[:len(data)-1])
	}
	return f.File.Write(data)
}
func (f *faultFile) Sync() error {
	if f.at == "file sync" {
		return errPersistence
	}
	return f.File.Sync()
}
func (f *faultFile) Close() error {
	err := f.File.Close()
	if f.at == "close" {
		return errors.Join(err, errPersistence)
	}
	return err
}

func TestFilesystemFailureNeverAcknowledgesOrContinues(t *testing.T) {
	for _, tc := range []struct{ at, summary, file, cause string }{
		{"open", "Cannot stage device state", "firmware.json.pending", "injected persistence failure"},
		{"write", "Cannot persist device state", "firmware.json.pending", "injected persistence failure"},
		{"short write", "Cannot persist device state", "firmware.json.pending", "short write"},
		{"file sync", "Cannot persist device state", "firmware.json.pending", "injected persistence failure"},
		{"close", "Cannot persist device state", "firmware.json.pending", "injected persistence failure"},
		{"rename", "Cannot replace device state", "firmware.json", "injected persistence failure"},
		{"directory sync", "Cannot persist device state directory", ".", "injected persistence failure"},
	} {
		t.Run(tc.at, func(t *testing.T) {
			filesystem := &faultFilesystem{FileSystem: testfs.New(t)}
			if err := Initialize(t.Context(), filesystem, ZeroTrust); err != nil {
				t.Fatal(err)
			}
			store, err := Open(t.Context(), filesystem)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			}()
			filesystem.at = tc.at
			_, err = store.Handle(t.Context(), DPU, Request{Operation: SetMode, ID: 1, Mode: TrustedHost, Generation: 1})
			expected := tc.summary + "\n  state file: " + tc.file + "\n  system error: " + tc.cause
			if err == nil || err.Error() != expected {
				t.Fatalf("diagnostic: %v; want %s", err, expected)
			}
			if tc.at != "short write" && !errors.Is(err, errPersistence) {
				t.Fatalf("lost cause: %v", err)
			}
			filesystem.at = ""
			if _, err := store.Query(t.Context()); err == nil {
				t.Fatal("failed store continued serving")
			}
			if _, _, err := store.NVConfig(t.Context(), DPU, NVHostPrivilege, false, false, make([]byte, 4)); err == nil {
				t.Fatal("failed store served MFT")
			}
			reopened, err := Open(t.Context(), filesystem)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := reopened.Close(); err != nil {
					t.Error(err)
				}
			}()
			actual, err := reopened.Query(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			expectedMode := ZeroTrust
			if tc.at == "directory sync" {
				expectedMode = TrustedHost
			}
			if actual.Mode != expectedMode {
				t.Fatalf("restart: %+v", actual)
			}
		})
	}
}

func TestInterruptedInitializationDoesNotRestoreFactoryState(t *testing.T) {
	filesystem := &faultFilesystem{FileSystem: testfs.New(t), at: "write"}
	if err := Initialize(t.Context(), filesystem, ZeroTrust); !errors.Is(err, errPersistence) {
		t.Fatalf("initialization: %v", err)
	}
	filesystem.at = ""
	if err := Initialize(t.Context(), filesystem, TrustedHost); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("reinitialized: %v", err)
	}
	if _, err := Open(t.Context(), filesystem); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("opened partial state: %v", err)
	}
}

func TestStateValidationFailsClosed(t *testing.T) {
	for _, data := range []string{
		`{"version":2,"mode":2,"generation":1,"nv":{},"effective":{},"resets":{}}`,
		`{"version":1,"mode":2,"generation":1,"nv":{},"effective":{"num_vfs":17},"resets":{}}`,
		`{"version":1,"mode":2,"generation":1,"nv":{"128":"AA=="},"effective":{},"resets":{}}`,
		`{"version":1,"mode":2,"generation":1,"nv":{},"effective":{},"resets":{"0":true}}`,
	} {
		filesystem := testfs.New(t)
		if err := writeTestState(filesystem, []byte(data)); err != nil {
			t.Fatal(err)
		}
		_, err := Open(t.Context(), filesystem)
		if err == nil || err.Error() != "Device firmware state is invalid" {
			t.Fatalf("validation: %v", err)
		}
	}
	filesystem := testfs.New(t)
	if err := writeTestState(filesystem, []byte(strings.Repeat(" ", maxStateBytes+1))); err != nil {
		t.Fatal(err)
	}
	_, err := Open(t.Context(), filesystem)
	if err == nil || err.Error() != "Device firmware state exceeds its size limit\n  state file: firmware.json" {
		t.Fatalf("size bound: %v", err)
	}
}
