// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/config"
	ovstypes "github.com/k8snetworkplumbingwg/ovs-cni/pkg/types"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/utils"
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

func TestLateDELAfterRebootPreservesNewSFOwner(t *testing.T) {
	oldCache, oldFallback := utils.DefaultCacheDir, utils.OldDefaultCacheDir
	utils.DefaultCacheDir, utils.OldDefaultCacheDir = t.TempDir(), t.TempDir()
	t.Cleanup(func() { utils.DefaultCacheDir, utils.OldDefaultCacheDir = oldCache, oldFallback })
	for _, cacheDir := range []string{utils.DefaultCacheDir, utils.OldDefaultCacheDir} {
		t.Run(filepath.Base(cacheDir), func(t *testing.T) {
			root := t.TempDir()
			args := &skel.CmdArgs{ContainerID: "old-pod", IfName: "p1_if", StdinData: []byte(`{"type":"ovs"}`)}
			// Empty netns and omitted deviceID exercise the dangerous native
			// fallback: discovering/resetting the device from the old ADD cache.
			path := filepath.Join(cacheDir, config.GetCRef(args.ContainerID, args.IfName))
			if err := os.WriteFile(path, []byte(`{"Netconf":{"deviceID":"mlx5_core.sf.37"}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			newRecord := []byte(`{"owner":"new-owner","device":"mlx5_core.sf.37"}`)
			pin := filepath.Join(root, "mlx5_core.sf.37.json")
			if err := os.WriteFile(pin, newRecord, 0o600); err != nil {
				t.Fatal(err)
			}
			for attempt := 0; attempt < 2; attempt++ {
				err := adaptSFCall("DEL", args, func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil }, func(*skel.CmdArgs) error {
					if attempt == 0 {
						t.Fatal("late DEL reached native cleanup for reallocated SF")
					}
					return nil // Subsequent native DEL sees no old cache.
				}, root)
				if err != nil {
					t.Fatal(err)
				}
			}
			got, err := os.ReadFile(pin)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(newRecord) {
				t.Fatalf("new owner changed: %s", got)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("old cache retained: %v", err)
			}
		})
	}
}

func TestCachedSFDeviceDiagnostic(t *testing.T) {
	oldCache, oldFallback := utils.DefaultCacheDir, utils.OldDefaultCacheDir
	utils.DefaultCacheDir, utils.OldDefaultCacheDir = t.TempDir(), t.TempDir()
	t.Cleanup(func() { utils.DefaultCacheDir, utils.OldDefaultCacheDir = oldCache, oldFallback })
	args := &skel.CmdArgs{ContainerID: "invalid", IfName: "p1_if"}
	if err := utils.SaveCache(config.GetCRef(args.ContainerID, args.IfName), &ovstypes.CachedNetConf{}); err != nil {
		t.Fatal(err)
	}
	if _, err := cachedSFDevice(args); err == nil || err.Error() != "Cached SF attachment has no network configuration" {
		t.Fatalf("unexpected diagnostic: %v", err)
	}
}
