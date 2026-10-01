// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked && cni_cleanup_repro

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/config"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/ovsdb"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/plugin"
	ovstypes "github.com/k8snetworkplumbingwg/ovs-cni/pkg/types"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/utils"
)

// The external fixture must own a private OVS database and a destroyed network
// namespace. Never point this test at a deployed DPU's OVS socket.
func TestReproDELAfterNamespaceLoss(t *testing.T) {
	socket, netns := os.Getenv("NICO_CNI_REPRO_SOCKET"), os.Getenv("NICO_CNI_REPRO_NETNS")
	if socket == "" || netns == "" {
		t.Skip("requires the disposable namespace/OVS fixture")
	}
	if !strings.HasPrefix(socket, "unix:/tmp/nico-cni-cleanup-repro.") {
		t.Fatal("refusing a socket outside the private reproduction directory")
	}
	if _, err := os.Stat(netns); !os.IsNotExist(err) {
		t.Fatalf("fixture namespace must already be gone, stat error: %v", err)
	}
	if _, err := os.Stat("/sys/class/net/pf0sf35"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixture representor must already be gone: %v", err)
	} else {
		t.Logf("confirmed missing kernel representor: %v", err)
	}
	oldCache, oldFallback := utils.DefaultCacheDir, utils.OldDefaultCacheDir
	utils.DefaultCacheDir, utils.OldDefaultCacheDir = t.TempDir(), t.TempDir()
	t.Cleanup(func() { utils.DefaultCacheDir, utils.OldDefaultCacheDir = oldCache, oldFallback })
	input, err := json.Marshal(map[string]any{
		"cniVersion": "0.4.0", "type": "ovs", "name": "cleanup-repro", "bridge": "br-hbn",
		"deviceID": "mlx5_core.sf.35", "interface_type": "dpdk", "socket_file": socket,
	})
	if err != nil {
		t.Fatal(err)
	}
	args := &skel.CmdArgs{ContainerID: "cleanup-repro", Netns: netns, IfName: "p1_if", StdinData: input}
	var netconf ovstypes.NetConf
	if err := json.Unmarshal(input, &netconf); err != nil {
		t.Fatal(err)
	}
	netconf.InterfaceType = "system" // Exactly what the wrapper cached during ADD.
	if err := utils.SaveCache(config.GetCRef(args.ContainerID, args.IfName),
		&ovstypes.CachedNetConf{Netconf: &netconf, OrigIfName: "sf35"}); err != nil {
		t.Fatal(err)
	}
	vsctl := func(arguments ...string) string {
		t.Helper()
		command := exec.Command("ovs-vsctl", append([]string{"--timeout=5", "--no-wait", "--db=" + socket}, arguments...)...)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("private OVS query failed: %v: %s", err, output)
		}
		return strings.TrimSpace(string(output))
	}
	if got := vsctl("port-to-br", "pf0sf35"); got != "br-hbn" {
		t.Fatalf("expected old HBN attachment, got %q", got)
	}
	called := false
	var nativeErr error
	adapterErr := adaptCall("DEL", args,
		func(string) (bool, error) {
			t.Fatal("DEL must not probe already-removed hardware")
			return false, nil
		},
		func(a *skel.CmdArgs) error {
			called = true
			nativeErr = plugin.CmdDel(a)
			return nativeErr
		})
	remaining := vsctl("--if-exists", "get", "Port", "pf0sf35", "name")
	t.Logf("adapted DEL: upstream_called=%t port_remaining=%q error=%v", called, remaining, adapterErr)
	if !called || remaining != "" {
		t.Fatalf("adapter did not clean the stale OVS port: delegated=%t remaining=%q", called, remaining)
	}
	// Missing hardware remains a native failure, not a false-success shim fix.
	if nativeErr == nil || !strings.Contains(nativeErr.Error(), "failed to open container netns") || !errors.Is(adapterErr, nativeErr) {
		t.Fatalf("lost expected native namespace error: native=%v adapted=%v", nativeErr, adapterErr)
	}
	if _, err := os.Stat(filepath.Join(utils.DefaultCacheDir, config.GetCRef(args.ContainerID, args.IfName))); err != nil {
		t.Fatalf("expected cache retained for incomplete hardware cleanup: %v", err)
	}
	vsctl("add-port", "br-sfc", "pf0sf35")
	if got := vsctl("port-to-br", "pf0sf35"); got != "br-sfc" {
		t.Fatalf("cleaned OVS port name could not be reused on br-sfc: %q", got)
	}
	t.Log("cleaned OVS port name can be reused on br-sfc; missing-endpoint error and retry cache were preserved")
}

func TestReproNativeCrossBridgeReuse(t *testing.T) {
	socket := os.Getenv("NICO_CNI_REPRO_SOCKET")
	if socket == "" {
		t.Skip("requires the disposable OVS fixture")
	}
	if !strings.HasPrefix(socket, "unix:/tmp/nico-cni-cleanup-repro.") {
		t.Fatal("refusing a socket outside the private reproduction directory")
	}
	driver, err := ovsdb.NewOvsBridgeDriver("br-sfc", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer driver.OvsClient.Close()
	err = driver.DeletePort("pf0sf36") // Fixture owns this port on br-hbn.
	if err == nil || !strings.Contains(err.Error(), "referential integrity violation") {
		t.Fatalf("expected the observed cross-bridge deletion error, got %v", err)
	}
	t.Logf("reproduced native cross-bridge failure: %v", err)
}
