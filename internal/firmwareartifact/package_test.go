// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package firmwareartifact_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/firmwareartifact"
	"github.com/nvidia-dev/vmctl/internal/firmwareartifact/firmwaretest"
)

func TestLayerRoundTripAndRejectUnsafeEntries(t *testing.T) {
	b, err := firmwaretest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	layer, err := firmwareartifact.EncodeLayer(b.Firmware)
	if err != nil {
		t.Fatal(err)
	}
	got, err := firmwareartifact.DecodeLayer(b.Metadata, layer)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, b.Firmware) {
		t.Fatal("payload changed")
	}
	for _, header := range []*tar.Header{
		{Name: "../firmware.bin", Typeflag: tar.TypeReg, Size: int64(len(b.Firmware))},
		{Name: "firmware.bin", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "firmware.bin", Typeflag: tar.TypeReg, Size: int64(len(b.Firmware)) + 1},
	} {
		var out bytes.Buffer
		gz := gzip.NewWriter(&out)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg {
			if _, err := tw.Write(make([]byte, header.Size)); err != nil {
				t.Fatal(err)
			}
		}
		if err := errors.Join(tw.Close(), gz.Close()); err != nil {
			t.Fatal(err)
		}
		if _, err := firmwareartifact.DecodeLayer(b.Metadata, out.Bytes()); err == nil {
			t.Fatalf("accepted header %+v", header)
		}
	}
	if _, err := firmwareartifact.DecodeLayer(b.Metadata, layer[:len(layer)-4]); err == nil {
		t.Fatal("truncated layer accepted")
	}
}
func TestMetadataRejectsInvalidAndUnknownFields(t *testing.T) {
	b, err := firmwaretest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{
		strings.Replace(string(b.Config), `"schema":`, `"unknown":42,"schema":`, 1),
		string(b.Config) + " {}",
		strings.Replace(string(b.Config), `"unknown"`, `"linux"`, 1),
		strings.Replace(string(b.Config), `"q35"`, `"q35","q35"`, 1),
		strings.Replace(string(b.Config), `"amd64"`, `"riscv64"`, 1),
	} {
		if _, err := firmwareartifact.Decode([]byte(data)); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
	err = firmwareartifact.CheckGuest(b.Metadata, "aarch64", "")
	const want = "firmware package is incompatible with this guest\n  guest architecture: arm64\n  guest machine: virt\n  package architecture: amd64\n  supported machines: q35"
	if err == nil || err.Error() != want {
		t.Fatalf("diagnostic=%v", err)
	}
}
