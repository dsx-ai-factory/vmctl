// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked && cni_cleanup_repro

package main

import (
	"errors"
	"fmt"
	"github.com/containernetworking/cni/pkg/skel"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/ovsdb"
)

func TestSFPortCrossBridgeReplacement(t *testing.T) {
	socket := os.Getenv("NICO_CNI_REPRO_SOCKET")
	if socket == "" {
		t.Skip("requires private OVSDB fixture")
	}
	if !strings.HasPrefix(socket, "unix:/tmp/nico-cni-cleanup-repro.") {
		t.Fatal("refusing non-fixture OVS socket")
	}
	driver, err := ovsdb.NewOvsDriver(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.OvsClient.Close)
	for _, tc := range []struct {
		name, from, to, owner string
		home, remove          bool
		want                  string
	}{
		{"hbn-to-sfc", "br-hbn", "br-sfc", "ovs-cni.network.kubevirt.io", true, true, ""},
		{"sfc-to-hbn", "br-sfc", "br-hbn", "ovs-cni.network.kubevirt.io", true, true, ""},
		{"same-bridge", "br-hbn", "br-hbn", "ovs-cni.network.kubevirt.io", true, false, ""},
		{"live-endpoint", "br-hbn", "br-sfc", "ovs-cni.network.kubevirt.io", false, false, "Cannot replace OVS attachment while modeled SF is in a pod namespace"},
		{"foreign-owner", "br-hbn", "br-sfc", "other-cni", true, false, "Cannot remove obsolete modeled SF OVS attachment\n  system error: port not created by ovs-cni"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := "reg-" + tc.name
			vsctl := func(args ...string) string {
				t.Helper()
				out, err := exec.Command("ovs-vsctl", append([]string{"--timeout=5", "--no-wait", "--db=" + socket}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("ovs-vsctl %v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			vsctl("add-port", tc.from, port, "--", "set", "Port", port, "external_ids:owner="+tc.owner)
			before := vsctl("get", "Port", port, "_uuid")
			args := &skel.CmdArgs{StdinData: []byte(fmt.Sprintf(`{"type":"ovs","deviceID":"mlx5_core.sf.2","interface_type":"system","bridge":%q,"socket_file":%q}`, tc.to, socket))}
			// Exercise the production native pre-ADD path. Only kernel identity
			// discovery is substituted; all bridge queries/deletions are real.
			err := nativePortHandler("ADD", func(*skel.CmdArgs) error {
				present, err := driver.IsPortPresent(port)
				if err != nil {
					return err
				}
				if present && tc.remove {
					return (&ovsdb.OvsBridgeDriver{OvsDriver: *driver, OvsBridgeName: tc.to}).DeletePort(port)
				}
				return nil
			}, func(args *skel.CmdArgs) error {
				return prepareNativeSFPort(args, func(string) (bool, error) { return true, nil }, func(string) (string, error) { return port, nil }, func(string) (bool, error) { return tc.home, nil })
			})(args)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || err.Error() != tc.want {
				t.Fatalf("error=%v; want %q", err, tc.want)
			}
			if tc.remove {
				if got := vsctl("--if-exists", "get", "Port", port, "name"); got != "" {
					t.Fatalf("old port remains: %q", got)
				}
				vsctl("add-port", tc.to, port)
				if got := vsctl("port-to-br", port); got != tc.to {
					t.Fatalf("destination=%q", got)
				}
			} else {
				if got := vsctl("get", "Port", port, "_uuid"); got != before {
					t.Fatalf("existing attachment replaced: %s", got)
				}
				if got := vsctl("port-to-br", port); got != tc.from {
					t.Fatalf("existing attachment moved: %s", got)
				}
			}
			vsctl("del-port", port)
		})
	}
	if err := reconcileSFPort(driver, "br-sfc", "no-existing-port", func() (bool, error) { t.Fatal("probed absent port"); return false, nil }); err != nil {
		t.Fatal(err)
	}
	// Keep identity/probe failures visible rather than treating them as free.
	want := errors.New("representor replaced")
	out, err := exec.Command("ovs-vsctl", "--timeout=5", "--no-wait", "--db="+socket, "add-port", "br-hbn", "reg-probe-error").CombinedOutput()
	if err != nil {
		t.Fatalf("seed error: %v: %s", err, out)
	}
	if err := reconcileSFPort(driver, "br-sfc", "reg-probe-error", func() (bool, error) { return false, want }); !errors.Is(err, want) {
		t.Fatalf("lost identity error: %v", err)
	}
}
