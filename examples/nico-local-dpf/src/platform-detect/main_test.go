// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"errors"
	"testing"
)

func TestVirtualBlueFieldPlatform(t *testing.T) {
	var output bytes.Buffer
	if err := run(nil, &output); err != nil {
		t.Fatal(err)
	}
	if output.String() != "qemu,bluefield" {
		t.Fatalf("platform = %q, want native virtual-BlueField identity without a newline", output.String())
	}
}

func TestRejectArguments(t *testing.T) {
	var output bytes.Buffer
	if err := run([]string{"--physical"}, &output); err == nil || err.Error() != "usage: platform-detect (no arguments)" {
		t.Fatalf("argument error = %v", err)
	}
	if output.Len() != 0 {
		t.Fatal("invalid invocation produced a hardware identity")
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestOutputFailure(t *testing.T) {
	want := errors.New("closed output")
	if err := run(nil, failingWriter{want}); !errors.Is(err, want) {
		t.Fatalf("write error = %v; want wrapped output failure", err)
	}
}
