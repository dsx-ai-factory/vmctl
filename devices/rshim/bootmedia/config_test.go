// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package bootmedia

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strconv"
	"testing"

	filebackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/fat32"
	"github.com/diskfs/go-diskfs/partition/gpt"
)

func TestBuildDeliversGuestConfigWithoutChangingOriginalInitramfs(t *testing.T) {
	raw, original := fixture(t, loader)
	config := []byte("# guest-only script\nNAME='résumé'\nTOKEN='$(never-on-host)'\n")
	raw = append(raw, config...)
	raw = append(raw, make([]byte, (-len(raw))&7)...)
	storage := testFS(t)
	if _, err := Build(t.Context(), storage, bytes.NewReader(raw), int64(len(raw)), "boot.raw"); err != nil {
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
	fat, err := fat32.Read(filebackend.New(file, true), int64(part.End-part.Start+1)*512, int64(part.Start)*512, 512)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := fat.OpenFile("/INITRD", os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(entry)
	if err := errors.Join(readErr, entry.Close()); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, original) {
		t.Fatal("original compressed initramfs changed")
	}
	validateConfigArchive(t, data[len(original):], len(original), config)
}

func validateConfigArchive(t *testing.T, data []byte, offset int, config []byte) {
	t.Helper()
	for len(data) > 0 && data[0] == 0 {
		data = data[1:]
		offset++
	}
	seen := make(map[string]bool)
	for len(data) >= 110 {
		if offset%4 != 0 || string(data[:6]) != "070701" {
			t.Fatalf("unaligned or invalid newc header at %d", offset)
		}
		field := func(index int) int {
			n, err := strconv.ParseUint(string(data[6+8*index:14+8*index]), 16, 32)
			if err != nil {
				t.Fatal(err)
			}
			return int(n)
		}
		mode, uid, gid, size, nameSize := field(1), field(2), field(3), field(6), field(11)
		if uid != 0 || gid != 0 || nameSize < 1 || 110+nameSize > len(data) || data[109+nameSize] != 0 {
			t.Fatal("invalid owner or filename")
		}
		name := string(data[110 : 109+nameSize])
		start := (110 + nameSize + 3) &^ 3
		end := (start + size + 3) &^ 3
		if end > len(data) || seen[name] {
			t.Fatal("truncated or duplicate archive entry")
		}
		seen[name] = true
		switch name {
		case "etc":
			if mode != 0o040755 || size != 0 {
				t.Fatal("wrong parent directory")
			}
		case "etc/bf.cfg":
			if mode != 0o100600 || !bytes.Equal(data[start:start+size], config) {
				t.Fatal("configuration contents or permissions changed")
			}
		case "TRAILER!!!":
			if size != 0 || len(data) != end || len(seen) != 3 {
				t.Fatal("invalid trailer or missing configuration")
			}
			return
		default:
			t.Fatalf("unexpected guest file %q", name)
		}
		data = data[end:]
		offset += end
	}
	t.Fatal("missing archive trailer")
}

func TestConfigArchiveAlignment(t *testing.T) {
	for size := int64(0); size < 4; size++ {
		validateConfigArchive(t, configArchive([]byte("a\n"), size), int(size), []byte("a\n"))
	}
	if len(configArchive(nil, 1)) != 0 {
		t.Fatal("empty configuration changed the initramfs")
	}
}
