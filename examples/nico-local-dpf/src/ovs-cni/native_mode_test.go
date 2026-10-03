// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeMarkerMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "marker")
	if n, e := nativeMarkerMode(p); n || e != nil {
		t.Fatalf("absent %v %v", n, e)
	}
	if e := os.WriteFile(p, []byte(""), 0600); e != nil {
		t.Fatal(e)
	}
	if n, e := nativeMarkerMode(p); !n || e != nil {
		t.Fatalf("present %v %v", n, e)
	}
	if n, e := nativeMarkerMode(filepath.Dir(p)); n || e == nil {
		t.Fatal("directory marker accepted")
	}
	loop := filepath.Join(filepath.Dir(p), "loop")
	if e := os.Symlink("loop", loop); e != nil {
		t.Fatal(e)
	}
	if n, e := nativeMarkerMode(loop); n || e == nil {
		t.Fatal("inspection error silently chose mode")
	}
}
func TestNativeExternalByteIdentical(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK", "DEL"} {
		for _, input := range []string{"not json", ` { "type":"ovs", "deviceID":"mlx5_core.sf.2", "interface_type":"dpdk", "mtu":9215,"args":{"cni":{"mtu":9215}},"unknown":9007199254740993 } `} {
			want := errors.New("upstream sentinel")
			var out, errout bytes.Buffer
			calls := 0
			e := runWithMode(command, "p0_if", bytes.NewBufferString(input), &out, &errout, func(string) (bool, error) { t.Fatal("native device probe"); return false, nil }, func(got []byte, o, se io.Writer) error {
				calls++
				if string(got) != input || o != &out || se != &errout {
					t.Fatal("delegate arguments changed")
				}
				return want
			}, func() (bool, error) { return true, nil })
			if e != want || calls != 1 {
				t.Fatalf("delegation calls%d err%v", calls, e)
			}
		}
	}
}
func TestNativeExternalMarkerError(t *testing.T) {
	want := errors.New("marker denied")
	e := runWithMode("ADD", "p0_if", bytes.NewBufferString(`{}`), io.Discard, io.Discard, func(string) (bool, error) { t.Fatal("probe after marker failure"); return false, nil }, func([]byte, io.Writer, io.Writer) error { t.Fatal("delegate after marker failure"); return nil }, func() (bool, error) { return false, want })
	if e != want {
		t.Fatal("lost marker error")
	}
}
