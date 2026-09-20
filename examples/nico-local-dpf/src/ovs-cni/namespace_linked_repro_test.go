// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked && cni_cleanup_repro

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/config"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/plugin"
	ovstypes "github.com/k8snetworkplumbingwg/ovs-cni/pkg/types"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/utils"
	utilfs "github.com/k8snetworkplumbingwg/sriovnet/pkg/utils/filesystem"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// Exercise real kernel lifetime and unchanged native DEL, without a device
// plugin, Multus, or vswitchd. The fixture owns a private container/OVSDB.
func TestSFNamespaceLifetime(t *testing.T) {
	socket := os.Getenv("NICO_CNI_REPRO_SOCKET")
	if socket == "" {
		t.Skip("requires the disposable namespace/OVS fixture")
	}
	if !strings.HasPrefix(socket, "unix:/tmp/nico-cni-cleanup-repro.") {
		t.Fatal("refusing a socket outside the private reproduction directory")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Fatal("requires a disposable container", err)
	}
	command := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	command("ip", "link", "add", "sf37", "type", "veth", "peer", "name", "pf0sf37")
	command("ip", "link", "property", "add", "dev", "sf37", "altname", "nico-sf-lifetime-test")
	rep, err := netlink.LinkByName("pf0sf37")
	if err != nil {
		t.Fatal(err)
	}
	repIndex := rep.Attrs().Index
	root := t.TempDir()
	// Only hardware sysfs is modeled. Native CNI, kernel links, namespaces,
	// namespace pins, and OVSDB are real in this test.
	fs, teardown, err := utilfs.NewFakeFs(filepath.Join(t.TempDir(), "sysfs"))
	if err != nil {
		t.Fatal(err)
	}
	oldFS := utilfs.Fs
	utilfs.Fs = fs
	t.Cleanup(func() { utilfs.Fs = oldFS; teardown() })
	for path, contents := range map[string]string{
		"/sys/class/net/p0/phys_switch_id":                           "00112233",
		"/sys/class/net/p0/phys_port_name":                           "p0",
		"/sys/class/net/pf0sf37/phys_port_name":                      "pf0sf37",
		"/sys/class/net/p0/device/net/pf0sf37":                       "",
		"/sys/bus/pci/devices/0000:03:00.0/net/p0":                   "",
		"/sys/bus/pci/devices/0000:03:00.0/mlx5_core.sf.37/sfnum":    "37",
		"/sys/bus/pci/devices/0000:03:00.0/mlx5_core.sf.37/net/sf37": "",
	} {
		if err := fs.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := fs.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := fs.MkdirAll("/sys/bus/auxiliary/devices", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fs.Symlink("/sys/bus/pci/devices/0000:03:00.0/mlx5_core.sf.37", "/sys/bus/auxiliary/devices/mlx5_core.sf.37"); err != nil {
		t.Fatal(err)
	}
	oldCache, oldFallback := utils.DefaultCacheDir, utils.OldDefaultCacheDir
	utils.DefaultCacheDir, utils.OldDefaultCacheDir = t.TempDir(), t.TempDir()
	t.Cleanup(func() { utils.DefaultCacheDir, utils.OldDefaultCacheDir = oldCache, oldFallback })
	var previous *skel.CmdArgs
	for _, container := range []string{"sf-first", "sf-reused", "sf-normal", "sf-partial", "sf-early", "sf-system"} {
		t.Logf("lifecycle case: %s", container)
		command("ip", "netns", "add", container)
		input := []byte(fmt.Sprintf(`{"cniVersion":"0.4.0","type":"ovs","name":"sf-lifetime","bridge":"br-sfc","deviceID":"mlx5_core.sf.37","interface_type":"dpdk","socket_file":%q}`, socket))
		if container == "sf-system" {
			input = []byte(strings.Replace(string(input), `"dpdk"`, `"system"`, 1))
		}
		if container == "sf-first" {
			// Model a reboot: the kernel SF is home, while OVS retains its old
			// attachment on the other bridge. ADD must clear that row first.
			command("ovs-vsctl", "--timeout=5", "--no-wait", "--db="+socket, "add-port", "br-hbn", "pf0sf37", "--", "set", "Port", "pf0sf37", "external_ids:owner=ovs-cni.network.kubevirt.io")
		}
		args := &skel.CmdArgs{ContainerID: container, Netns: "/run/netns/" + container, IfName: "p1_if", StdinData: input}
		partialFailure := errors.New("native ADD failed")
		var addFailure error
		if container == "sf-partial" || container == "sf-early" {
			addFailure = partialFailure
		}
		err := adaptSFCall("ADD", args, func(string) (bool, error) { return true, nil }, func(a *skel.CmdArgs) error {
			if a.Netns != args.Netns {
				t.Fatalf("changed public CNI namespace: %s", a.Netns)
			}
			if container == "sf-first" {
				if got := command("ovs-vsctl", "--timeout=5", "--no-wait", "--db="+socket, "--if-exists", "get", "Port", "pf0sf37", "name"); got != "" {
					t.Fatalf("ADD retained cross-bridge attachment before native delegation: %q", got)
				}
			}
			var conf ovstypes.NetConf
			if err := json.Unmarshal(a.StdinData, &conf); err != nil {
				return err
			}
			conf.SocketFile = socket
			if err := utils.SaveCache(config.GetCRef(a.ContainerID, a.IfName), &ovstypes.CachedNetConf{Netconf: &conf, OrigIfName: "sf37"}); err != nil {
				return err
			}
			if container == "sf-early" {
				return addFailure
			}
			command("ip", "link", "set", "sf37", "netns", container)
			// Failure after moving but before renaming is recoverable through
			// the SF's persistent altname, not an assumed pod interface name.
			if container == "sf-partial" {
				return addFailure
			}
			command("ip", "-n", container, "link", "set", "sf37", "name", a.IfName)
			command("ovs-vsctl", "--timeout=5", "--no-wait", "--db="+socket, "add-port", "br-sfc", "pf0sf37", "--", "set", "Port", "pf0sf37",
				"external_ids:owner=ovs-cni.network.kubevirt.io", "external_ids:contIface="+a.IfName, "external_ids:contNetns="+a.Netns)
			return nil
		}, root)
		if !errors.Is(err, addFailure) {
			t.Fatalf("ADD error=%v, want %v", err, addFailure)
		}
		if previous != nil {
			if err := adaptSFCall("DEL", previous, func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil }, plugin.CmdDel, root); err != nil {
				t.Fatalf("late previous-owner DEL: %v", err)
			}
		}
		if container != "sf-normal" {
			command("ip", "netns", "delete", container)
		}
		// Kernel namespace destruction is asynchronous; an immediate lookup
		// can falsely pass even without a pin.
		for until := time.Now().Add(250 * time.Millisecond); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
			rep, err = netlink.LinkByName("pf0sf37")
			if err != nil {
				t.Fatalf("pod teardown destroyed the advertised SF without any hardware delete: %v", err)
			}
		}
		if rep.Attrs().Index != repIndex {
			t.Fatal("SF was recreated instead of surviving")
		}
		// Exercise both missing-path and empty-netns DEL conventions.
		if container == "sf-reused" {
			args.Netns = ""
		}
		// Check failure propagation and ownership while cleanup is pending.
		wantFailure := errors.New("native DEL failed")
		if err := adaptSFCall("DEL", args, func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil }, func(*skel.CmdArgs) error { return wantFailure }, root); !errors.Is(err, wantFailure) {
			t.Fatalf("lost native DEL error: %v", err)
		}
		var pinStat unix.Statfs_t
		if err := unix.Statfs(filepath.Join(root, "mlx5_core.sf.37"), &pinStat); err != nil || pinStat.Type != unix.NSFS_MAGIC {
			t.Fatalf("failed DEL released its pin: type=%x err=%v", pinStat.Type, err)
		}
		other := *args
		other.ContainerID = "must-not-steal"
		if err := adaptSFCall("ADD", &other, func(string) (bool, error) { return true, nil }, func(*skel.CmdArgs) error { t.Fatal("stole allocated SF"); return nil }, root); err == nil || err.Error() != "Modeled SF is still owned by another attachment" {
			t.Fatalf("missing ownership conflict diagnostic: %v", err)
		}
		if err := adaptSFCall("DEL", args, func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil }, plugin.CmdDel, root); err != nil {
			t.Fatal(err)
		}
		if _, err := netlink.LinkByName("sf37"); err != nil {
			t.Fatalf("native cleanup did not make the same SF reusable: %v", err)
		}
		if got := command("ovs-vsctl", "--timeout=5", "--no-wait", "--db="+socket, "--if-exists", "get", "Port", "pf0sf37", "name"); got != "" {
			t.Fatalf("native DEL left its OVS port: %q", got)
		}
		for _, path := range []string{filepath.Join(root, "mlx5_core.sf.37"), filepath.Join(root, "mlx5_core.sf.37.json"), filepath.Join(utils.DefaultCacheDir, config.GetCRef(args.ContainerID, args.IfName))} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cleanup left %s: %v", path, err)
			}
		}
		if err := adaptSFCall("DEL", args, func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil }, plugin.CmdDel, root); err != nil {
			t.Fatalf("repeated DEL: %v", err)
		}
		if container == "sf-normal" {
			command("ip", "netns", "delete", container)
		}
		previous = args
	}
	// An explicit hardware removal is not an invitation to resurrect it, and
	// must not reintroduce the old bug where hardware probing blocks native DEL.
	command("ip", "netns", "add", "sf-removed")
	removed := &skel.CmdArgs{ContainerID: "sf-removed", Netns: "/run/netns/sf-removed", IfName: "p1_if", StdinData: previous.StdinData}
	if err := adaptSFCall("ADD", removed, func(string) (bool, error) { return true, nil }, func(*skel.CmdArgs) error {
		command("ip", "link", "set", "sf37", "netns", "sf-removed")
		return nil
	}, root); err != nil {
		t.Fatal(err)
	}
	command("ip", "link", "delete", "pf0sf37")
	called := false
	nativeFailure := errors.New("native missing hardware")
	if err := adaptSFCall("DEL", removed, func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil }, func(*skel.CmdArgs) error {
		called = true
		return nativeFailure
	}, root); !called || !errors.Is(err, nativeFailure) {
		t.Fatalf("hardware removal blocked native cleanup: called=%t err=%v", called, err)
	}
	if _, err := netlink.LinkByName("sf37"); err == nil {
		t.Fatal("explicit hardware deletion left the endpoint alive")
	}
	command("ip", "netns", "delete", "sf-removed")
	if err := unix.Unmount(filepath.Join(root, "mlx5_core.sf.37"), 0); err != nil {
		t.Fatal(err)
	}
}

func TestSFNamespaceSharedPod(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("NICO_CNI_REPRO_SOCKET"), "unix:/tmp/nico-cni-cleanup-repro.") {
		t.Skip("requires the disposable namespace fixture")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Fatal(err)
	}
	command := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("ip", args...).CombinedOutput(); err != nil {
			t.Fatalf("ip %v: %v: %s", args, err, out)
		}
	}
	root := t.TempDir()
	command("netns", "add", "sf-shared")
	var attachments []*skel.CmdArgs
	for _, number := range []int{38, 39} {
		endpoint, rep := fmt.Sprintf("sf%d", number), fmt.Sprintf("pf0sf%d", number)
		command("link", "add", endpoint, "type", "veth", "peer", "name", rep)
		command("link", "property", "add", "dev", endpoint, "altname", fmt.Sprintf("nico-sf-shared-test-%d", number))
		args := &skel.CmdArgs{ContainerID: "shared-pod", Netns: "/run/netns/sf-shared", IfName: fmt.Sprintf("p%d_if", number-38),
			StdinData: []byte(fmt.Sprintf(`{"type":"ovs","deviceID":"mlx5_core.sf.%d","interface_type":"dpdk"}`, number))}
		if err := adaptSFCall("ADD", args, func(string) (bool, error) { return true, nil }, func(*skel.CmdArgs) error {
			command("link", "set", endpoint, "netns", "sf-shared")
			command("-n", "sf-shared", "link", "set", endpoint, "name", args.IfName)
			return nil
		}, root); err != nil {
			t.Fatal(err)
		}
		// Repeating pin acquisition must not stack mounts; one DEL releases it.
		if err := adaptSFCall("ADD", args, func(string) (bool, error) { return true, nil }, func(*skel.CmdArgs) error { return nil }, root); err != nil {
			t.Fatal(err)
		}
		// A native no-op (e.g. missing native cache) must not release a pin
		// while the endpoint is still in the live namespace.
		if err := adaptSFCall("DEL", args, func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil }, func(*skel.CmdArgs) error { return nil }, root); err == nil || err.Error() != "Native CNI cleanup left the modeled SF in its pod namespace" {
			t.Fatalf("unsafe no-op cleanup: %v", err)
		}
		attachments = append(attachments, args)
	}
	command("netns", "delete", "sf-shared")
	for index, args := range attachments {
		args.Netns = ""
		if err := adaptSFCall("DEL", args, func(string) (bool, error) { t.Fatal("DEL probed hardware"); return false, nil }, func(a *skel.CmdArgs) error {
			if a.Netns != "" {
				t.Fatal("expected hardware-returned native cleanup")
			}
			return nil
		}, root); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			for until := time.Now().Add(250 * time.Millisecond); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
				if _, err := netlink.LinkByName("pf0sf39"); err != nil {
					t.Fatalf("detaching first SF destroyed second SF: %v", err)
				}
			}
			if _, err := netlink.LinkByName("sf39"); err == nil {
				t.Fatal("detaching first SF stole the second endpoint")
			}
		}
	}
	for _, number := range []int{38, 39} {
		if _, err := netlink.LinkByName(fmt.Sprintf("sf%d", number)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, fmt.Sprintf("mlx5_core.sf.%d", number))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left namespace pin: %v", err)
		}
		command("link", "delete", fmt.Sprintf("pf0sf%d", number))
	}
}
