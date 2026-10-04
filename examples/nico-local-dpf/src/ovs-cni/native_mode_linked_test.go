// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"bytes"
	"errors"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
)

func TestNativeLinkedBypassesAllAdaptation(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK", "DEL"} {
		for _, input := range []string{"not json", ` {"type":"ovs","interface_type":"dpdk","deviceID":"mlx5_core.sf.2","mtu":9215,"unknown":9007199254740993} `} {
			args := &skel.CmdArgs{ContainerID: "old-cache-owner", Netns: "/missing/ns", IfName: "p0_if", Args: "literal", Path: "/cni", StdinData: []byte(input)}
			original := bytes.Clone(args.StdinData)
			want := errors.New("upstream")
			calls := 0
			h := linkedModeHandler(command, func(got *skel.CmdArgs) error {
				calls++
				if got != args || !bytes.Equal(got.StdinData, original) {
					t.Fatal("native args changed")
				}
				return want
			}, func() (bool, error) { return true, nil }, func(string) (bool, error) { t.Fatal("native modeled probe"); return false, nil }, func(*skel.CmdArgs) error { t.Fatal("native port preparation"); return nil })
			if e := h(args); e != want || calls != 1 {
				t.Fatalf("delegation calls%d err%v", calls, e)
			}
		}
	}
}
func TestNativeLinkedAbsentPreservesSoftware(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK", "DEL"} {
		args := &skel.CmdArgs{IfName: "p0_if", StdinData: []byte(`{"type":"ovs","interface_type":"dpdk","deviceID":"mlx5_core.sf.2","mtu":1500}`)}
		probes, prepares := 0, 0
		h := linkedModeHandler(command, func(got *skel.CmdArgs) error {
			if command == "DEL" {
				if !bytes.Equal(got.StdinData, args.StdinData) {
					t.Fatal("legacy cache DEL changed")
				}
			} else if !bytes.Contains(got.StdinData, []byte(`"interface_type":"system"`)) || !bytes.Contains(got.StdinData, []byte(`"mtu":1550`)) {
				t.Fatal("software translation missing")
			}
			return nil
		}, func() (bool, error) { return false, nil }, func(string) (bool, error) { probes++; return true, nil }, func(*skel.CmdArgs) error { prepares++; return nil })
		if e := h(args); e != nil {
			t.Fatal(e)
		}
		wantProbe, wantPrepare := 1, 0
		if command == "ADD" {
			wantPrepare = 1
		}
		if command == "DEL" {
			wantProbe = 0
		}
		if probes != wantProbe || prepares != wantPrepare {
			t.Fatalf("%s probe%d prepare%d", command, probes, prepares)
		}
	}
}
