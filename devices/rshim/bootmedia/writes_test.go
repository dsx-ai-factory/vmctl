// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package bootmedia

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"testing"

	filebackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/fat32"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type countedMediaFile struct {
	device.File
	written int64
}

func (f *countedMediaFile) WriteAt(p []byte, offset int64) (int, error) {
	n, err := f.File.WriteAt(p, offset)
	f.written += int64(n)
	return n, err
}

func TestFATPayloadWriteHasBoundedMetadataOverhead(t *testing.T) {
	storage := testFS(t)
	file, err := storage.OpenFile("fat.raw", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := file.Truncate(64 * MiB); err != nil {
		t.Fatal(err)
	}
	counted := &countedMediaFile{File: file}
	fat, err := fat32.Create(filebackend.New(counted, false), 64*MiB, 0, 512, "TEST", true)
	if err != nil {
		t.Fatal(err)
	}
	// A small representative payload exposes repeated allocation-table writes
	// without a slow timing assertion or a full-size production BFB fixture.
	payload := bytes.Repeat([]byte("unaltered initramfs bytes"), 1<<20)
	counted.written = 0
	if err := writeFile(t.Context(), fat, "/INITRD", bytes.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	if counted.written > 3*int64(len(payload)) {
		t.Fatalf("FAT staging wrote %d bytes for a %d-byte payload; metadata amplification exceeds 3x", counted.written, len(payload))
	}
	entry, err := fat.OpenFile("/INITRD", os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	size, readErr := io.Copy(digest, entry)
	if err := errors.Join(readErr, entry.Close()); err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(payload)
	if size != int64(len(payload)) || !bytes.Equal(digest.Sum(nil), want[:]) {
		t.Fatal("buffering changed the staged payload")
	}
}
