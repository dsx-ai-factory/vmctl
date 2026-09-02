// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvue

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWriteAtomicSynchronizesContentsBeforePublishing(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "state.json")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	events := []string{}
	err := writeAtomicWithSync(
		path,
		[]byte("new\n"),
		0o600,
		func(temporary *os.File) error {
			contents, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if string(contents) != "old\n" {
				t.Fatalf("projection was published before temporary-file sync: %q", contents)
			}
			events = append(events, "file")
			return temporary.Sync()
		},
		func(parent string) error {
			contents, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if string(contents) != "new\n" {
				t.Fatalf("projection was not published before directory sync: %q", contents)
			}
			events = append(events, "directory")
			return syncDirectory(parent)
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"file", "directory"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("sync events = %v, want %v", events, want)
	}
}

func TestWriteAtomicDoesNotPublishWhenContentSyncFails(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "state.json")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantErr := errors.New("sync failed")
	err := writeAtomicWithSync(
		path,
		[]byte("new\n"),
		0o600,
		func(*os.File) error { return wantErr },
		func(string) error {
			t.Fatal("directory sync ran after temporary-file sync failed")
			return nil
		},
	)
	if !errors.Is(err, wantErr) {
		t.Fatalf("write error = %v, want %v", err, wantErr)
	}
	contents, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(contents) != "old\n" {
		t.Fatalf("failed durable write replaced projection: %q", contents)
	}
}
