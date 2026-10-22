// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package bootmedia

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"testing"

	filebackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/fat32"
	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/nvidia-dev/vmctl/internal/devicefs"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/ulikunitz/xz/lzma"
)

func testFS(t *testing.T) device.FileSystem {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	owner, err := devicefs.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := owner.Close(); err != nil {
			t.Error(err)
		}
	})
	result, err := owner.FS()
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func record(id byte, payload []byte) []byte {
	raw := make([]byte, 24+(len(payload)+7)&^7)
	copy(raw[24:], payload)
	binary.LittleEndian.PutUint64(raw, 0x13026642|1<<32|2<<36|3<<52|uint64(id)<<56)
	binary.LittleEndian.PutUint64(raw[8:], uint64(len(payload))|uint64(crc32.ChecksumIEEE(raw[24:]))<<32)
	return raw
}
func fixture(t *testing.T, kernel []byte) (stream, compressedInitrd []byte) {
	t.Helper()
	var compressed, initrd bytes.Buffer
	w, err := lzma.NewWriter(&compressed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(kernel); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(&initrd)
	if _, err := z.Write([]byte("test data, not a bootable initramfs")); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return append(record(62, compressed.Bytes()), record(63, initrd.Bytes())...), initrd.Bytes()
}

func TestBuildPreservesEFIAndCompressedInitramfs(t *testing.T) {
	// The small adapter is a valid PE input for packaging tests, not a Linux
	// kernel. Guest boot qualification uses the genuine BFB separately.
	raw, initrd := fixture(t, loader)
	storage := testFS(t)
	media, err := Build(t.Context(), storage, bytes.NewReader(raw), int64(len(raw)), "boot.raw")
	if err != nil {
		t.Fatal(err)
	}
	file, err := storage.OpenFile("boot.raw", os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	table, err := gpt.Read(file, 512, 512)
	if err != nil {
		t.Fatal(err)
	}
	part := table.Partitions[0]
	if part.Type != gpt.EFISystemPartition {
		t.Fatal(part)
	}
	fat, err := fat32.Read(filebackend.New(file, true), int64(part.End-part.Start+1)*512, int64(part.Start)*512, 512)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]byte{"/EFI/BOOT/BOOTAA64.EFI": loader, "/LINUX.EFI": loader, "/INITRD": initrd, "/CMDLINE": []byte(CommandLine)} {
		entry, err := fat.OpenFile(path, os.O_RDONLY)
		if err != nil {
			t.Fatal(err)
		}
		got, readErr := io.ReadAll(entry)
		if err := errors.Join(readErr, entry.Close()); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s changed during packaging", path)
		}
	}
	digest := sha256.New()
	count, err := io.Copy(digest, io.NewSectionReader(file, 0, media.SizeBytes))
	if err != nil {
		t.Fatal(err)
	}
	if count != media.SizeBytes || fmt.Sprintf("%x", digest.Sum(nil)) != media.SHA256 {
		t.Fatal("handoff digest does not cover whole media")
	}
	entries, err := fs.ReadDir(storage, ".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "boot.raw" {
		t.Fatalf("staging leaked: %v", entries)
	}
}

func TestRejectedImagesLeaveNoStaging(t *testing.T) {
	valid, _ := fixture(t, loader)
	invalidEFI, _ := fixture(t, []byte("not an EFI image"))
	corrupt := append([]byte(nil), valid...)
	corrupt[len(corrupt)-1] ^= 1
	dictionary := make([]byte, 13)
	dictionary[0] = 0x5d
	binary.LittleEndian.PutUint32(dictionary[1:], 1<<30)
	largeDictionary := append(record(62, dictionary), record(63, make([]byte, 10))...)
	for name, raw := range map[string][]byte{"checksum": corrupt, "truncated": valid[:len(valid)-8], "invalid EFI": invalidEFI, "dictionary bound": largeDictionary, "missing kernel": record(63, make([]byte, 10)), "duplicate": append(append([]byte(nil), valid...), valid...)} {
		t.Run(name, func(t *testing.T) {
			storage := testFS(t)
			if _, err := Build(t.Context(), storage, bytes.NewReader(raw), int64(len(raw)), "boot.raw"); err == nil {
				t.Fatal("accepted invalid BFB")
			}
			entries, err := fs.ReadDir(storage, ".")
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("staging leaked: %v", entries)
			}
		})
	}
}

func TestCancelledBuildDoesNotCreateMedia(t *testing.T) {
	raw, _ := fixture(t, loader)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	storage := testFS(t)
	if _, err := Build(ctx, storage, bytes.NewReader(raw), int64(len(raw)), "boot.raw"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(storage, ".")
	if err != nil || len(entries) != 0 {
		t.Fatalf("files=%v error=%v", entries, err)
	}
}
