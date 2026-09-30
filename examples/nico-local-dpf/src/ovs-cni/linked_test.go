// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
	ovstypes "github.com/k8snetworkplumbingwg/ovs-cni/pkg/types"
)

func TestLinkedUplinkHeadroomReachesStockConfiguration(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK"} {
		original := skel.CmdArgs{ContainerID: "allocation", Netns: "/run/netns/pod", IfName: "p0_if", Args: "IgnoreUnknown=1", Path: "/opt/cni/bin",
			StdinData: []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.0","interface_type":"dpdk","mtu":9000,"args":{"cni":{"mtu":1500}}}`)}
		before := original
		called := false
		err := adaptCall(command, &original, func(string) (bool, error) { return true, nil }, func(args *skel.CmdArgs) error {
			called = true
			var config ovstypes.NetConf
			if err := json.Unmarshal(args.StdinData, &config); err != nil {
				return err
			}
			if config.InterfaceType != "system" || config.MTU != 9000 || config.Args == nil || config.Args.CNI == nil || config.Args.CNI.MTU != 1550 {
				t.Fatalf("stock CNI did not receive 50-byte uplink headroom: %s", args.StdinData)
			}
			copy := *args
			copy.StdinData = before.StdinData
			if !reflect.DeepEqual(copy, before) {
				t.Fatalf("changed non-JSON CNI arguments: %#v", copy)
			}
			return nil
		})
		if err != nil || !called || !reflect.DeepEqual(original, before) {
			t.Fatalf("error=%v called=%v original=%#v", err, called, original)
		}
	}
}

func TestLinkedCallPreservesArgumentsAndHandlerError(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK"} {
		t.Run(command, func(t *testing.T) {
			original := skel.CmdArgs{ContainerID: "allocation", Netns: "/run/netns/pod", IfName: "p0_if", Args: "IgnoreUnknown=1", Path: "/opt/cni/bin",
				StdinData: []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.0","interface_type":"dpdk","future":18446744073709551615}`)}
			before := original
			want := errors.New("original handler error")
			err := adaptCall(command, &original, func(string) (bool, error) { return true, nil }, func(args *skel.CmdArgs) error {
				if !strings.Contains(string(args.StdinData), `"interface_type":"system"`) || !strings.Contains(string(args.StdinData), "18446744073709551615") {
					t.Fatalf("unexpected translated request: %s", args.StdinData)
				}
				copy := *args
				copy.StdinData = before.StdinData
				if !reflect.DeepEqual(copy, before) {
					t.Fatalf("changed CNI arguments: %#v", copy)
				}
				return want
			})
			if !errors.Is(err, want) || !reflect.DeepEqual(original, before) {
				t.Fatalf("lost error or mutated caller: %v, %#v", err, original)
			}
		})
	}
}

func TestLinkedDELBypassesHardwareAndPreservesArguments(t *testing.T) {
	for _, netns := range []string{"", "/run/netns/deleted-pod"} {
		original := skel.CmdArgs{ContainerID: "allocation", Netns: netns, IfName: "p1_if", Args: "IgnoreUnknown=1", Path: "/opt/cni/bin",
			StdinData: []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.35","interface_type":"dpdk"}`)}
		before := original
		want := errors.New("native cleanup failure")
		err := adaptCall("DEL", &original,
			func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil },
			func(args *skel.CmdArgs) error {
				if !reflect.DeepEqual(*args, before) {
					t.Fatalf("changed DEL arguments: %#v", args)
				}
				return want
			})
		if !errors.Is(err, want) || !reflect.DeepEqual(original, before) {
			t.Fatalf("lost native error or mutated caller: %v, %#v", err, original)
		}
	}
}

func TestLinkedCallDoesNotHideProbeFailure(t *testing.T) {
	want := errors.New("hardware probe failure")
	err := adaptCall("ADD", &skel.CmdArgs{StdinData: []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.0","interface_type":"dpdk"}`)},
		func(string) (bool, error) { return false, want },
		func(*skel.CmdArgs) error { t.Fatal("called handler after probe failed"); return nil })
	if !errors.Is(err, want) {
		t.Fatalf("lost probe error: %v", err)
	}
}

func TestLinkedCallLeavesMalformedInputToUpstream(t *testing.T) {
	err := adaptCall("ADD", &skel.CmdArgs{StdinData: []byte("{")},
		func(string) (bool, error) { t.Fatal("probed malformed request"); return false, nil },
		func(args *skel.CmdArgs) error {
			if string(args.StdinData) != "{" {
				t.Fatalf("changed malformed input: %s", args.StdinData)
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNativeSFReachesStockAsSystemWithoutSyntheticLifetime(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK"} {
		args := &skel.CmdArgs{IfName: "p0_if", Netns: "/missing/native-netns", StdinData: []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.2","interface_type":"dpdk","mtu":1500}`)}
		called := false
		err := adaptDeviceCall(command, args, func(string) (bool, error) { return true, nil }, func(string) (bool, error) { return false, nil }, func(adapted *skel.CmdArgs) error {
			called = true
			var conf ovstypes.NetConf
			if err := json.Unmarshal(adapted.StdinData, &conf); err != nil {
				return err
			}
			if conf.InterfaceType != "system" || conf.MTU != 1550 {
				t.Fatalf("native request not translated: %s", adapted.StdinData)
			}
			return nil
		}, t.TempDir())
		if err != nil || !called {
			t.Fatalf("error=%v called=%v", err, called)
		}
	}
}

func TestNativePortPreparationPrecedesADDOnly(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK", "DEL"} {
		calls := []string{}
		args := &skel.CmdArgs{}
		handler := nativePortHandler(command, func(got *skel.CmdArgs) error {
			if got != args {
				t.Fatal("CNI arguments changed")
			}
			calls = append(calls, "upstream")
			return nil
		}, func(*skel.CmdArgs) error { calls = append(calls, "prepare"); return nil })
		if err := handler(args); err != nil {
			t.Fatal(err)
		}
		want := []string{"upstream"}
		if command == "ADD" {
			want = []string{"prepare", "upstream"}
		}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("%s: %v want %v", command, calls, want)
		}
	}
	want := errors.New("old attachment still active")
	err := nativePortHandler("ADD", func(*skel.CmdArgs) error { t.Fatal("upstream ran after failed preparation"); return nil }, func(*skel.CmdArgs) error { return want })(&skel.CmdArgs{})
	if !errors.Is(err, want) {
		t.Fatalf("lost preparation error: %v", err)
	}
}
