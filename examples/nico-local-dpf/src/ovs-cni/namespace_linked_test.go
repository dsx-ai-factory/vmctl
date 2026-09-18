//go:build ovs_cni_linked

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
)

func TestSFNamespacePassThrough(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK", "DEL"} {
		root := filepath.Join(t.TempDir(), "pins")
		args := &skel.CmdArgs{ContainerID: "pod", Netns: "/missing/netns", IfName: "p1_if", StdinData: []byte(`{"type":"ovs","interface_type":"dpdk","deviceID":"mlx5_core.sf.37"}`)}
		want := errors.New("native error")
		err := adaptSFCall(command, args, func(string) (bool, error) {
			if command == "DEL" {
				t.Fatal("DEL must not probe")
			}
			return false, nil // Real hardware must never be pinned.
		}, func(got *skel.CmdArgs) error {
			if !reflect.DeepEqual(got, args) {
				t.Fatalf("changed native arguments: %#v", got)
			}
			return want
		}, root)
		if !errors.Is(err, want) {
			t.Fatalf("lost native failure: %v", err)
		}
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created pins for unmodeled hardware: %v", err)
		}
	}
}
