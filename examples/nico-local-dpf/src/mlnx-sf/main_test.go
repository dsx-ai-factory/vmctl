// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
)

func TestEnsureVethNetdevsRemovesNewPairWhenIdentityFails(t *testing.T) {
	wantErr := errors.New("altname rejected")
	var calls [][]string
	runner := func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		if len(args) > 1 && args[1] == "property" {
			return wantErr
		}
		return nil
	}
	err := ensureVethNetdevs(netRootEnvironment(t.TempDir()), runner, "sf7", "pf0sf7", "pci/0000:03:00.0/229383")
	if !errors.Is(err, wantErr) {
		t.Fatalf("identity error = %v", err)
	}
	want := "Cannot identify the modeled SF endpoint\n  endpoint: sf7\n  hint: Check that the guest kernel and iproute2 support alternative interface names."
	if err.Error() != want {
		t.Fatalf("diagnostic = %q, want %q", err.Error(), want)
	}
	if len(calls) != 3 || !reflect.DeepEqual(calls[2], []string{"ip", "link", "delete", "dev", "sf7"}) {
		t.Fatalf("unidentified pair was not cleaned up: %v", calls)
	}
}

func TestRestoreReplaysPersistedSFs(t *testing.T) {
	directory := t.TempDir()
	want := []hardwarestate.SF{
		{Number: 3, Device: "0000:03:00.0", Trusted: false},
		{Number: 9, Device: "0000:03:00.0", Trusted: true},
	}
	if err := hardwarestate.SaveSFs(directory, want); err != nil {
		t.Fatalf("save SF state: %v", err)
	}
	var got []hardwarestate.SF
	if err := restore(directory, func(number int, device string, trusted bool) error {
		got = append(got, hardwarestate.SF{Number: number, Device: device, Trusted: trusted})
		return nil
	}); err != nil {
		t.Fatalf("restore() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restored SFs = %#v, want %#v", got, want)
	}
}

func TestCreateExistingSFRestoresAuxiliaryIdentityWhileEndpointIsAllocated(t *testing.T) {
	stateDirectory := t.TempDir()
	hardwareRoot := t.TempDir()
	netRoot := t.TempDir()
	const (
		number    = 7
		device    = "0000:03:00.0"
		auxiliary = "mlx5_core.sf.7"
	)
	if err := hardwarestate.SaveSFs(stateDirectory, []hardwarestate.SF{{
		Number: number, Device: device, AuxDev: auxiliary, Netdev: "sf7",
	}}); err != nil {
		t.Fatalf("save SF state: %v", err)
	}
	// The representor remains in the host while CNI owns the function
	// endpoint, matching an allocated SF during hardware-init restart.
	writeVethFixture(t, netRoot, "pf0sf7", "42", "41")
	getenv := func(name string) string {
		switch name {
		case "NICO_LOCAL_HARDWARE_SYSFS_ROOT":
			return hardwareRoot
		case "NICO_LOCAL_NET_SYSFS_ROOT":
			return netRoot
		default:
			return ""
		}
	}
	runner := func(string, ...string) error {
		t.Fatal("command called while endpoint is allocated to a pod")
		return nil
	}
	var mountSource, mountTarget string
	mount := func(source, target string) error {
		mountSource, mountTarget = source, target
		return nil
	}
	pin := func(string) error {
		t.Fatal("pin called while endpoint is allocated to a pod")
		return nil
	}

	if err := createSF(stateDirectory, number, device, false, getenv, runner, mount, pin); err != nil {
		t.Fatalf("createSF() error = %v", err)
	}
	if info, err := os.Stat(filepath.Join(hardwareRoot, "pci", "devices", device, auxiliary, "net")); err != nil {
		t.Fatalf("stat restored auxiliary net directory: %v", err)
	} else if !info.IsDir() {
		t.Fatal("restored auxiliary net path is not a directory")
	}
	if target, err := os.Readlink(filepath.Join(hardwareRoot, "auxiliary", "devices", auxiliary)); err != nil {
		t.Fatalf("read restored auxiliary bus link: %v", err)
	} else if target != "/sys/bus/pci/devices/0000:03:00.0/mlx5_core.sf.7" {
		t.Fatalf("restored auxiliary bus link = %q", target)
	}
	parentLink := filepath.Join(hardwareRoot, "pci", "devices", device, "net", "pf0sf7")
	if target, err := os.Readlink(parentLink); err != nil {
		t.Fatalf("read restored parent PCI representor link: %v", err)
	} else if target != "/sys/class/net/pf0sf7" {
		t.Fatalf("restored parent PCI representor link = %q", target)
	}
	modeledRepresentor := filepath.Join(hardwareRoot, "net", "pf0sf7")
	if mountSource != modeledRepresentor || mountTarget != filepath.Join(netRoot, "pf0sf7") {
		t.Fatalf("representor mount = (%q, %q), want (%q, %q)", mountSource, mountTarget, modeledRepresentor, filepath.Join(netRoot, "pf0sf7"))
	}
}

func TestCreateAuxiliaryFilesModelsPCIRelationships(t *testing.T) {
	root := t.TempDir()
	getenv := func(name string) string {
		if name == "NICO_LOCAL_HARDWARE_SYSFS_ROOT" {
			return root
		}
		return ""
	}
	const (
		auxiliary = "mlx5_core.sf.7"
		device    = "0000:03:00.0"
		netdev    = "sf7"
	)
	staleNetDirectory := filepath.Join(root, "pci", "devices", device, auxiliary, "net")
	if err := os.MkdirAll(staleNetDirectory, 0o755); err != nil {
		t.Fatalf("create stale auxiliary net directory: %v", err)
	}
	if err := os.Symlink("/sys/class/net/pf0sf7", filepath.Join(staleNetDirectory, "pf0sf7")); err != nil {
		t.Fatalf("create stale representor link: %v", err)
	}

	if err := createAuxiliaryFiles(getenv, auxiliary, device, netdev, 7); err != nil {
		t.Fatalf("createAuxiliaryFiles() error = %v", err)
	}
	deviceDirectory := filepath.Join(root, "pci", "devices", device, auxiliary)
	sfNumber, err := os.ReadFile(filepath.Join(deviceDirectory, "sfnum"))
	if err != nil {
		t.Fatalf("read SF number: %v", err)
	}
	if string(sfNumber) != "7\n" {
		t.Fatalf("SF number = %q", sfNumber)
	}
	netLink, err := os.Readlink(filepath.Join(deviceDirectory, "net", netdev))
	if err != nil {
		t.Fatalf("read netdev link: %v", err)
	}
	if netLink != "/sys/class/net/sf7" {
		t.Fatalf("netdev link = %q", netLink)
	}
	if _, err := os.Lstat(filepath.Join(deviceDirectory, "net", "pf0sf7")); !os.IsNotExist(err) {
		t.Fatalf("stale representor link remains: %v", err)
	}
	busLink, err := os.Readlink(filepath.Join(root, "auxiliary", "devices", auxiliary))
	if err != nil {
		t.Fatalf("read auxiliary bus link: %v", err)
	}
	if busLink != "/sys/bus/pci/devices/0000:03:00.0/mlx5_core.sf.7" {
		t.Fatalf("auxiliary bus link = %q", busLink)
	}
	if _, err := os.Stat(filepath.Join(deviceDirectory, "driver", "unbind")); err != nil {
		t.Fatalf("stat modeled unbind control: %v", err)
	}
	if info, err := os.Stat(filepath.Join(deviceDirectory, "infiniband", "rxe7")); err != nil {
		t.Fatalf("stat modeled auxiliary RDMA device: %v", err)
	} else if !info.IsDir() {
		t.Fatal("modeled auxiliary RDMA device is not a directory")
	}
}

func TestSoftwareRDMABackingNetdevUsesStableRepresentor(t *testing.T) {
	if got, want := softwareRDMABackingNetdev("sf7", "pf0sf7"), "pf0sf7"; got != want {
		t.Fatalf("softwareRDMABackingNetdev() = %q, want %q", got, want)
	}
}

func TestEnsureSoftwareRDMABacksStableRepresentor(t *testing.T) {
	root := t.TempDir()
	getenv := func(name string) string {
		if name == "NICO_LOCAL_RDMA_SYSFS_ROOT" {
			return root
		}
		return ""
	}
	var calls [][]string
	runner := func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		return nil
	}

	if err := ensureSoftwareRDMA(getenv, runner, "pf0sf7", 7); err != nil {
		t.Fatalf("ensureSoftwareRDMA() error = %v", err)
	}
	want := [][]string{
		{"modprobe", "rdma_rxe"},
		{"rdma", "link", "add", "rxe7", "type", "rxe", "netdev", "pf0sf7"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("commands = %#v, want %#v", calls, want)
	}
}

func TestEnsureSoftwareRDMAKeepsExistingDevice(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "rxe7"), 0o755); err != nil {
		t.Fatalf("create existing RDMA device: %v", err)
	}
	getenv := func(name string) string {
		if name == "NICO_LOCAL_RDMA_SYSFS_ROOT" {
			return root
		}
		return ""
	}
	runner := func(string, ...string) error {
		t.Fatal("command called for existing RDMA device")
		return nil
	}

	if err := ensureSoftwareRDMA(getenv, runner, "sf7", 7); err != nil {
		t.Fatalf("ensureSoftwareRDMA() error = %v", err)
	}
}

func TestPinSoftwareRDMADevicePinsUverbsPath(t *testing.T) {
	deviceRoot := t.TempDir()
	mountInfo := filepath.Join(t.TempDir(), "mountinfo")
	device := filepath.Join(deviceRoot, "uverbs7")
	if err := os.WriteFile(device, nil, 0o600); err != nil {
		t.Fatalf("create uverbs fixture: %v", err)
	}
	if err := os.WriteFile(mountInfo, nil, 0o600); err != nil {
		t.Fatalf("create mountinfo fixture: %v", err)
	}
	getenv := func(name string) string {
		switch name {
		case "NICO_LOCAL_RDMA_DEV_ROOT":
			return deviceRoot
		case "NICO_LOCAL_MOUNTINFO_PATH":
			return mountInfo
		default:
			return ""
		}
	}
	var commands [][]string
	runner := func(name string, args ...string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}
	var pinned []string
	pinner := func(path string) error {
		pinned = append(pinned, path)
		return nil
	}

	if err := pinSoftwareRDMADevice(getenv, runner, pinner, 7); err != nil {
		t.Fatalf("pinSoftwareRDMADevice() error = %v", err)
	}
	if want := [][]string{{"udevadm", "settle", "--timeout=5"}}; !reflect.DeepEqual(commands, want) {
		t.Fatalf("commands = %#v, want %#v", commands, want)
	}
	if want := []string{device}; !reflect.DeepEqual(pinned, want) {
		t.Fatalf("pinned paths = %#v, want %#v", pinned, want)
	}
}

func TestPinSoftwareRDMADeviceKeepsExistingMount(t *testing.T) {
	deviceRoot := t.TempDir()
	mountInfo := filepath.Join(t.TempDir(), "mountinfo")
	device := filepath.Join(deviceRoot, "uverbs7")
	if err := os.WriteFile(device, nil, 0o600); err != nil {
		t.Fatalf("create uverbs fixture: %v", err)
	}
	line := "36 25 0:32 / " + device + " rw - devtmpfs devtmpfs rw\n"
	if err := os.WriteFile(mountInfo, []byte(line), 0o600); err != nil {
		t.Fatalf("create mountinfo fixture: %v", err)
	}
	getenv := func(name string) string {
		switch name {
		case "NICO_LOCAL_RDMA_DEV_ROOT":
			return deviceRoot
		case "NICO_LOCAL_MOUNTINFO_PATH":
			return mountInfo
		default:
			return ""
		}
	}
	runner := func(string, ...string) error { return nil }
	pinner := func(string) error {
		t.Fatal("pin called for an existing uverbs mount")
		return nil
	}

	if err := pinSoftwareRDMADevice(getenv, runner, pinner, 7); err != nil {
		t.Fatalf("pinSoftwareRDMADevice() error = %v", err)
	}
}

func TestEnsureVethNetdevsCreatesAndActivatesConnectedPair(t *testing.T) {
	netRoot := t.TempDir()
	getenv := func(name string) string {
		if name == "NICO_LOCAL_NET_SYSFS_ROOT" {
			return netRoot
		}
		return ""
	}
	var calls [][]string
	runner := func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		return nil
	}

	if err := ensureVethNetdevs(getenv, runner, "sf7", "pf0sf7", "pci/0000:03:00.0/229383"); err != nil {
		t.Fatalf("ensureVethNetdevs() error = %v", err)
	}
	want := [][]string{
		{"ip", "link", "add", "name", "sf7", "mtu", "9216", "type", "veth", "peer", "name", "pf0sf7", "mtu", "9216"},
		{"ip", "link", "property", "add", "dev", "sf7", "altname", hardwarestate.SFLinkIdentity("pci/0000:03:00.0/229383")},
		{"ethtool", "-K", "sf7", "tx", "off"},
		{"ip", "link", "set", "dev", "sf7", "up"},
		{"ethtool", "-K", "pf0sf7", "tx", "off"},
		{"ip", "link", "set", "dev", "pf0sf7", "up"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("commands = %#v, want %#v", calls, want)
	}
}

func TestEnsureVethNetdevsActivatesExistingConnectedPair(t *testing.T) {
	netRoot := t.TempDir()
	writeVethFixture(t, netRoot, "sf7", "41", "42")
	writeVethFixture(t, netRoot, "pf0sf7", "42", "41")
	getenv := netRootEnvironment(netRoot)
	var calls [][]string
	runner := func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		return nil
	}

	if err := ensureVethNetdevs(getenv, runner, "sf7", "pf0sf7", "pci/0000:03:00.0/229383"); err != nil {
		t.Fatalf("ensureVethNetdevs() error = %v", err)
	}
	want := [][]string{
		{"ethtool", "-K", "sf7", "tx", "off"},
		{"ip", "link", "set", "dev", "sf7", "up"},
		{"ethtool", "-K", "pf0sf7", "tx", "off"},
		{"ip", "link", "set", "dev", "pf0sf7", "up"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("commands = %#v, want %#v", calls, want)
	}
}

func TestEnsureVethNetdevsKeepsRepresentorWhileEndpointIsAllocated(t *testing.T) {
	netRoot := t.TempDir()
	writeVethFixture(t, netRoot, "pf0sf7", "42", "41")
	runner := func(string, ...string) error {
		t.Fatal("command called while endpoint is allocated to a pod")
		return nil
	}

	if err := ensureVethNetdevs(netRootEnvironment(netRoot), runner, "sf7", "pf0sf7", "pci/0000:03:00.0/229383"); err != nil {
		t.Fatalf("ensureVethNetdevs() error = %v", err)
	}
}

func TestEnsureVethNetdevsReportsChecksumConfigurationFailure(t *testing.T) {
	netRoot := t.TempDir()
	writeVethFixture(t, netRoot, "sf7", "41", "42")
	writeVethFixture(t, netRoot, "pf0sf7", "42", "41")
	cause := errors.New("operation rejected")
	runner := func(name string, args ...string) error {
		if name != "ethtool" {
			t.Fatalf("activated an SF before configuring checksums: %s %v", name, args)
		}
		return cause
	}
	err := ensureVethNetdevs(netRootEnvironment(netRoot), runner, "sf7", "pf0sf7", "pci/0000:03:00.0/229383")
	if !errors.Is(err, cause) {
		t.Fatalf("lost checksum configuration error: %v", err)
	}
	want := "Cannot disable modeled SF transmit checksum offload\n  interface: sf7\n  system error: operation rejected"
	if err.Error() != want {
		t.Fatalf("diagnostic = %q, want %q", err.Error(), want)
	}
}

func TestEnsureVethNetdevsRejectsLegacyDummyRepresentor(t *testing.T) {
	netRoot := t.TempDir()
	writeVethFixture(t, netRoot, "pf0sf7", "42", "42")
	runner := func(string, ...string) error {
		t.Fatal("command called for legacy dummy representor")
		return nil
	}

	err := ensureVethNetdevs(netRootEnvironment(netRoot), runner, "sf7", "pf0sf7", "pci/0000:03:00.0/229383")
	if err == nil || !strings.Contains(err.Error(), "has no connected peer") {
		t.Fatalf("ensureVethNetdevs() error = %v, want disconnected-representor error", err)
	}
}

func netRootEnvironment(root string) func(string) string {
	return func(name string) string {
		if name == "NICO_LOCAL_NET_SYSFS_ROOT" {
			return root
		}
		return ""
	}
}

func writeVethFixture(t *testing.T, root, name, index, peer string) {
	t.Helper()
	directory := filepath.Join(root, name)
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatalf("create %s netdev fixture: %v", name, err)
	}
	for attribute, value := range map[string]string{"ifindex": index, "iflink": peer} {
		if err := os.WriteFile(filepath.Join(directory, attribute), []byte(value+"\n"), 0o644); err != nil {
			t.Fatalf("write %s %s fixture: %v", name, attribute, err)
		}
	}
}

func TestPrepareRepresentorModelsSwitchdevIdentityAndPCIRelationship(t *testing.T) {
	root := t.TempDir()
	netRoot := t.TempDir()
	source := filepath.Join(netRoot, "pf0sf7")
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatalf("create source netdev: %v", err)
	}
	if err := os.WriteFile(filepath.Join(source, "ifindex"), []byte("42\n"), 0o444); err != nil {
		t.Fatalf("write source netdev attribute: %v", err)
	}
	getenv := func(name string) string {
		switch name {
		case "NICO_LOCAL_HARDWARE_SYSFS_ROOT":
			return root
		case "NICO_LOCAL_NET_SYSFS_ROOT":
			return netRoot
		default:
			return ""
		}
	}
	var mountSource, mountTarget string
	mount := func(source, target string) error {
		mountSource, mountTarget = source, target
		return nil
	}

	if err := prepareRepresentor(getenv, mount, "0000:03:00.0", "pf0sf7", 7); err != nil {
		t.Fatalf("prepareRepresentor() error = %v", err)
	}
	modeled := filepath.Join(root, "net", "pf0sf7")
	for name, want := range map[string]string{
		"ifindex":        "42\n",
		"phys_port_name": "pf0sf7\n",
		"phys_switch_id": "020000000001\n",
	} {
		value, err := os.ReadFile(filepath.Join(modeled, name))
		if err != nil {
			t.Fatalf("read modeled %s: %v", name, err)
		}
		if string(value) != want {
			t.Fatalf("modeled %s = %q, want %q", name, value, want)
		}
	}
	parentLink := filepath.Join(root, "pci", "devices", "0000:03:00.0", "net", "pf0sf7")
	if target, err := os.Readlink(parentLink); err != nil {
		t.Fatalf("read parent PCI netdev link: %v", err)
	} else if target != "/sys/class/net/pf0sf7" {
		t.Fatalf("parent PCI netdev link = %q", target)
	}
	if mountSource != modeled || mountTarget != source {
		t.Fatalf("mount = (%q, %q), want (%q, %q)", mountSource, mountTarget, modeled, source)
	}
}
