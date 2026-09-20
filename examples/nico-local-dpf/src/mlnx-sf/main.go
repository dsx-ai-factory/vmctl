// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// mlnx-sf models BlueField SF creation while backing every SF and its
// representor with a connected Linux veth pair that the example dataplane can
// attach to Open vSwitch.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Getenv, runCommand, mountBind, pinBindMount); err != nil {
		log.Printf("mlnx-sf: %v", err)
		os.Exit(1)
	}
}

type commandRunner func(string, ...string) error
type bindMounter func(string, string) error
type pathMounter func(string) error

func run(args []string, output io.Writer, getenv func(string) string, command commandRunner, mount bindMounter, pin pathMounter) error {
	directory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if directory == "" {
		directory = hardwarestate.DefaultDirectory
	}
	if len(args) == 3 && args[0] == "-a" && args[1] == "show" && args[2] == "-j" {
		return show(directory, output)
	}
	if len(args) == 1 && args[0] == "--restore" {
		return restore(directory, func(number int, device string, trusted bool) error {
			return createSF(directory, number, device, trusted, getenv, command, mount, pin)
		})
	}
	number, device, trusted, err := parseCreate(args)
	if err != nil {
		return err
	}
	return createSF(directory, number, device, trusted, getenv, command, mount, pin)
}

type sfCreator func(number int, device string, trusted bool) error

func restore(directory string, create sfCreator) error {
	state, err := hardwarestate.LoadSFs(directory)
	if err != nil {
		return err
	}
	for _, existing := range state {
		if err := create(existing.Number, existing.Device, existing.Trusted); err != nil {
			return fmt.Errorf("restore modeled SF %d: %w", existing.Number, err)
		}
	}
	return nil
}

func createSF(directory string, number int, device string, trusted bool, getenv func(string) string, command commandRunner, mount bindMounter, pin pathMounter) error {
	state, err := hardwarestate.LoadSFs(directory)
	if err != nil {
		return err
	}
	functionNetdev := fmt.Sprintf("sf%d", number)
	representorNetdev := fmt.Sprintf("pf0sf%d", number)
	key := fmt.Sprintf("pci/%s/%d", device, 229376+number)
	if existing, exists := hardwarestate.SFByNumber(state, number); exists {
		if err := ensureVethNetdevs(getenv, command, functionNetdev, representorNetdev, key); err != nil {
			return err
		}
		// The auxiliary device remains present while CNI moves the SF netdev
		// into a pod. Rebuild that persistent hardware identity before checking
		// whether the endpoint is currently visible in the host namespace.
		if err := createAuxiliaryFiles(getenv, existing.AuxDev, existing.Device, functionNetdev, existing.Number); err != nil {
			return err
		}
		// The representor remains in the host namespace while CNI owns the
		// function endpoint. Restore its switchdev attributes and parent-PCI
		// inventory even during an allocation; sriovnet discovers the
		// representor through the parent device's net directory.
		if err := prepareRepresentor(getenv, mount, existing.Device, representorNetdev, existing.Number); err != nil {
			return err
		}
		// CNI moves and renames the function endpoint into its pod. Do not
		// create a replacement device or RDMA binding while it is allocated.
		if _, err := os.Stat(filepath.Join(netSysfsRoot(getenv), functionNetdev)); errors.Is(err, os.ErrNotExist) { // #nosec G703 -- The netdev name is generated from the SF number under the boot-service sysfs root.
			return nil
		} else if err != nil {
			return fmt.Errorf("inspect SF endpoint: %w", err)
		}
		if err := ensureSoftwareRDMA(getenv, command, softwareRDMABackingNetdev(functionNetdev, representorNetdev), existing.Number); err != nil {
			return err
		}
		if err := pinSoftwareRDMADevice(getenv, command, pin, existing.Number); err != nil {
			return err
		}
		if existing.Netdev != functionNetdev {
			for index := range state {
				if state[index].Number == existing.Number {
					state[index].Netdev = functionNetdev
				}
			}
			return hardwarestate.SaveSFs(directory, state)
		}
		return nil
	}
	if err := ensureVethNetdevs(getenv, command, functionNetdev, representorNetdev, key); err != nil {
		return err
	}
	auxiliary := fmt.Sprintf("mlx5_core.sf.%d", number)
	if err := createAuxiliaryFiles(getenv, auxiliary, device, functionNetdev, number); err != nil {
		return err
	}
	if err := prepareRepresentor(getenv, mount, device, representorNetdev, number); err != nil {
		return err
	}
	if err := ensureSoftwareRDMA(getenv, command, softwareRDMABackingNetdev(functionNetdev, representorNetdev), number); err != nil {
		return err
	}
	if err := pinSoftwareRDMADevice(getenv, command, pin, number); err != nil {
		return err
	}
	state = append(state, hardwarestate.SF{
		Key: key, Netdev: functionNetdev, AuxDev: auxiliary, Device: device, Number: number, Trusted: trusted,
	})
	sort.Slice(state, func(left, right int) bool { return state[left].Number < state[right].Number })
	return hardwarestate.SaveSFs(directory, state)
}

func netSysfsRoot(getenv func(string) string) string {
	netRoot := getenv("NICO_LOCAL_NET_SYSFS_ROOT")
	if netRoot == "" {
		netRoot = "/sys/class/net"
	}
	return netRoot
}

func ensureVethNetdevs(getenv func(string) string, command commandRunner, endpoint, representor, key string) error {
	root := netSysfsRoot(getenv)
	_, repErr := os.Stat(filepath.Join(root, representor)) // #nosec G703 -- The representor is generated from an SF number under the boot-service sysfs root.
	if repErr != nil && !errors.Is(repErr, os.ErrNotExist) {
		return fmt.Errorf("inspect SF representor: %w", repErr)
	}
	_, endpointErr := os.Stat(filepath.Join(root, endpoint)) // #nosec G703 -- The endpoint is generated from an SF number under the boot-service sysfs root.
	if endpointErr != nil && !errors.Is(endpointErr, os.ErrNotExist) {
		return fmt.Errorf("inspect SF endpoint: %w", endpointErr)
	}
	if errors.Is(repErr, os.ErrNotExist) {
		if endpointErr == nil {
			return fmt.Errorf("SF endpoint %s exists without representor %s", endpoint, representor)
		}
		// Both sides need encapsulation headroom. NVUE may change the endpoint
		// MTU after CNI moves it; the root representor must not retain 1500 and
		// silently drop a full-sized tenant packet plus its VXLAN header.
		if err := command("ip", "link", "add", "name", endpoint, "mtu", "9216", "type", "veth", "peer", "name", representor, "mtu", "9216"); err != nil {
			return fmt.Errorf("create SF pair %s/%s: %w", endpoint, representor, err)
		}
		if err := command("ip", "link", "property", "add", "dev", endpoint, "altname", hardwarestate.SFLinkIdentity(key)); err != nil {
			identityErr := &diagnostic.Error{Code: diagnostic.CodeUnavailable,
				Summary: "Cannot identify the modeled SF endpoint", Cause: err,
				Fields: []diagnostic.Field{{Label: "endpoint", Value: endpoint}},
				Hint:   "Check that the guest kernel and iproute2 support alternative interface names."}
			if cleanupErr := command("ip", "link", "delete", "dev", endpoint); cleanupErr != nil {
				return errors.Join(identityErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable,
					Summary: "Cannot remove the unidentified SF pair", Cause: cleanupErr,
					Fields: []diagnostic.Field{{Label: "endpoint", Value: endpoint}}})
			}
			return identityErr
		}
	} else {
		index, err := os.ReadFile(filepath.Join(root, representor, "ifindex")) // #nosec G304,G703 -- The representor name is generated from the SF number and ifindex is a fixed sysfs attribute.
		if err != nil {
			return fmt.Errorf("read representor index: %w", err)
		}
		peer, err := os.ReadFile(filepath.Join(root, representor, "iflink")) // #nosec G304,G703 -- The representor name is generated from the SF number and iflink is a fixed sysfs attribute.
		if err != nil {
			return fmt.Errorf("read representor peer index: %w", err)
		}
		if strings.TrimSpace(string(index)) == strings.TrimSpace(string(peer)) {
			return fmt.Errorf("SF representor %s has no connected peer; rebuild the legacy dummy SF", representor)
		}
		if errors.Is(endpointErr, os.ErrNotExist) {
			return nil
		}
	}
	for _, netdev := range []string{endpoint, representor} {
		// The userspace OVS/system-port boundary carries Ethernet bytes, not
		// veth's CHECKSUM_PARTIAL metadata. Complete checksums in the kernel
		// before handing frames to it; there is no modeled SF offload engine.
		if err := command("ethtool", "-K", netdev, "tx", "off"); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable,
				Summary: "Cannot disable modeled SF transmit checksum offload", Cause: err,
				Fields: []diagnostic.Field{{Label: "interface", Value: netdev}}}
		}
		if err := command("ip", "link", "set", "dev", netdev, "up"); err != nil {
			return fmt.Errorf("activate SF netdev %s: %w", netdev, err)
		}
	}
	return nil
}

func prepareRepresentor(getenv func(string) string, mount bindMounter, device, netdev string, number int) error {
	root := getenv("NICO_LOCAL_HARDWARE_SYSFS_ROOT")
	if root == "" {
		root = "/run/nico-local-hardware-sysfs"
	}
	netRoot := getenv("NICO_LOCAL_NET_SYSFS_ROOT")
	if netRoot == "" {
		netRoot = "/sys/class/net"
	}
	source := filepath.Join(netRoot, netdev)
	modeled := filepath.Join(root, "net", netdev)
	if err := os.MkdirAll(modeled, 0o755); err != nil { // #nosec G301,G703 -- The boot-service mirror and generated SF name identify a public sysfs discovery directory.
		return fmt.Errorf("create modeled SF representor sysfs: %w", err)
	}
	for _, name := range []string{"address", "ifindex", "iflink", "mtu", "operstate", "type", "carrier", "dev_id", "dev_port"} {
		value, err := os.ReadFile(filepath.Join(source, name)) // #nosec G304,G703 -- The SF name is generated and attribute names come from a fixed list under the boot-service sysfs root.
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("read SF representor sysfs attribute %s: %w", name, err)
		}
		if err := os.Chmod(filepath.Join(modeled, name), 0o644); err != nil && !errors.Is(err, os.ErrNotExist) { // #nosec G302,G703 -- Only fixed sysfs attributes in the generated SF mirror are changed; public reads and root-only writes match sysfs.
			return fmt.Errorf("make modeled SF representor attribute %s writable: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(modeled, name), value, 0o644); err != nil { // #nosec G306,G703 -- Only fixed sysfs attributes in the generated SF mirror are written; public reads match kernel sysfs.
			return fmt.Errorf("write modeled SF representor attribute %s: %w", name, err)
		}
	}
	for name, value := range map[string]string{
		"phys_port_name": fmt.Sprintf("pf0sf%d\n", number),
		"phys_switch_id": "020000000001\n",
	} {
		if err := os.Chmod(filepath.Join(modeled, name), 0o644); err != nil && !errors.Is(err, os.ErrNotExist) { // #nosec G302,G703 -- Only fixed switch identity attributes in the generated SF mirror are changed; public reads match sysfs.
			return fmt.Errorf("make modeled SF representor attribute %s writable: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(modeled, name), []byte(value), 0o644); err != nil { // #nosec G306,G703 -- Only fixed switch identity attributes in the generated SF mirror are written; public reads match sysfs.
			return fmt.Errorf("write modeled SF representor attribute %s: %w", name, err)
		}
	}
	parentNet := filepath.Join(root, "pci", "devices", device, "net")
	if err := os.MkdirAll(parentNet, 0o755); err != nil { // #nosec G301,G703 -- The operator-selected PCI address and generated SF name identify a public modeled sysfs directory.
		return fmt.Errorf("create modeled BlueField net directory: %w", err)
	}
	parentLink := filepath.Join(parentNet, netdev)
	if err := os.Remove(parentLink); err != nil && !errors.Is(err, os.ErrNotExist) { // #nosec G703 -- The link is a generated SF name beneath the operator-selected PCI device in the boot-service sysfs mirror.
		return fmt.Errorf("replace modeled SF representor link: %w", err)
	}
	if err := os.Symlink(filepath.Join("/sys/class/net", netdev), parentLink); err != nil {
		return fmt.Errorf("link modeled SF representor to BlueField PCI device: %w", err)
	}
	target, err := filepath.EvalSymlinks(source)
	if err != nil {
		return fmt.Errorf("resolve SF representor sysfs directory: %w", err)
	}
	modeledInfo, err := os.Stat(modeled) // #nosec G703 -- The directory is the generated SF entry under the boot-service sysfs mirror.
	if err != nil {
		return fmt.Errorf("inspect modeled SF representor sysfs: %w", err)
	}
	targetInfo, err := os.Stat(target) // #nosec G703 -- The path resolves the generated SF entry from the kernel sysfs root.
	if err != nil {
		return fmt.Errorf("inspect SF representor sysfs: %w", err)
	}
	if os.SameFile(modeledInfo, targetInfo) {
		return nil
	}
	if err := mount(modeled, target); err != nil {
		return fmt.Errorf("attach modeled SF representor sysfs: %w", err)
	}
	return nil
}

func ensureSoftwareRDMA(getenv func(string) string, command commandRunner, netdev string, number int) error {
	root := getenv("NICO_LOCAL_RDMA_SYSFS_ROOT")
	if root == "" {
		root = "/sys/class/infiniband"
	}
	device := fmt.Sprintf("rxe%d", number)
	if _, err := os.Stat(filepath.Join(root, device)); err == nil { // #nosec G703 -- The RDMA name is generated from the SF number under the boot-service RDMA sysfs root.
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect modeled SF RDMA device %s: %w", device, err)
	}
	if err := command("modprobe", "rdma_rxe"); err != nil {
		return fmt.Errorf("load software RDMA transport: %w", err)
	}
	if err := command("rdma", "link", "add", device, "type", "rxe", "netdev", netdev); err != nil {
		return fmt.Errorf("create software RDMA device %s for %s: %w", device, netdev, err)
	}
	return nil
}

// softwareRDMABackingNetdev deliberately uses the representor. OVS CNI moves
// the function endpoint into the consumer pod, while the representor remains
// in the host namespace. Keeping RXE on the stable side preserves the uverbs
// device until containerd consumes the device-plugin allocation.
func softwareRDMABackingNetdev(_ string, representor string) string {
	return representor
}

// pinSoftwareRDMADevice keeps the host uverbs path alive while OVS CNI moves
// the RXE-backed SF into a pod network namespace. Without the bind mount, udev
// removes the host path before containerd consumes the device-plugin response.
func pinSoftwareRDMADevice(getenv func(string) string, command commandRunner, pin pathMounter, number int) error {
	root := getenv("NICO_LOCAL_RDMA_DEV_ROOT")
	if root == "" {
		root = "/dev/infiniband"
	}
	device := filepath.Join(root, fmt.Sprintf("uverbs%d", number))
	if err := command("udevadm", "settle", "--timeout=5"); err != nil {
		return fmt.Errorf("wait for modeled SF RDMA device %s: %w", device, err)
	}
	if _, err := os.Stat(device); err != nil { // #nosec G703 -- The device is a generated uverbs name under the boot-service device root.
		return fmt.Errorf("inspect modeled SF RDMA device node %s: %w", device, err)
	}
	mounted, err := isMountPoint(getenv, device)
	if err != nil {
		return err
	}
	if mounted {
		return nil
	}
	if err := pin(device); err != nil {
		return fmt.Errorf("pin modeled SF RDMA device node %s: %w", device, err)
	}
	return nil
}

func isMountPoint(getenv func(string) string, target string) (bool, error) {
	mountInfo := getenv("NICO_LOCAL_MOUNTINFO_PATH")
	if mountInfo == "" {
		mountInfo = "/proc/self/mountinfo"
	}
	content, err := os.ReadFile(mountInfo) // #nosec G304 -- The privileged service selects the mountinfo path; the default is /proc/self/mountinfo.
	if err != nil {
		return false, fmt.Errorf("read mount information: %w", err)
	}
	target = filepath.Clean(target)
	for line := range strings.SplitSeq(string(content), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 5 && fields[4] == target {
			return true, nil
		}
	}
	return false, nil
}

func parseCreate(args []string) (int, string, bool, error) {
	if len(args) != 6 && len(args) != 7 {
		return 0, "", false, errors.New("unsupported virtual SF operation")
	}
	if args[0] != "--action" || args[1] != "create" || args[2] != "--device" || args[3] == "" || args[4] != "--sfnum" {
		return 0, "", false, errors.New("unsupported virtual SF operation")
	}
	number, err := strconv.Atoi(args[5])
	if err != nil || number < 0 || number > 110 {
		return 0, "", false, fmt.Errorf("invalid SF number %q", args[5])
	}
	trusted := len(args) == 7 && args[6] == "-t"
	if len(args) == 7 && !trusted {
		return 0, "", false, errors.New("unsupported virtual SF option")
	}
	return number, args[3], trusted, nil
}

func show(directory string, output io.Writer) error {
	state, err := hardwarestate.LoadSFs(directory)
	if err != nil {
		return err
	}
	response := make(map[string]any, len(state))
	for _, sf := range state {
		response[sf.Key] = map[string]any{
			"type": "eth", "netdev": sf.Netdev, "flavour": "pcisf",
			"controller": 0, "pfnum": 0, "sfnum": sf.Number,
			"splittable": false,
			"function":   map[string]any{"state": "active", "opstate": "attached", "trust": trustValue(sf.Trusted)},
			"device":     sf.Device, "sfindex": sf.Key, "aux_dev": sf.AuxDev,
			"sf_netdev": sf.Netdev, "rdma_dev": "mlx5_0",
		}
	}
	if err := json.NewEncoder(output).Encode(response); err != nil {
		return fmt.Errorf("encode modeled SF inventory: %w", err)
	}
	return nil
}

func createAuxiliaryFiles(getenv func(string) string, auxiliary, device, netdev string, number int) error {
	root := getenv("NICO_LOCAL_HARDWARE_SYSFS_ROOT")
	if root == "" {
		root = "/run/nico-local-hardware-sysfs"
	}
	deviceDirectory := filepath.Join(root, "pci", "devices", device, auxiliary)
	deviceDriver := filepath.Join(deviceDirectory, "driver")
	if err := os.MkdirAll(deviceDriver, 0o755); err != nil { // #nosec G301,G703 -- The operator-selected PCI and generated auxiliary identities select a public directory in the boot-service sysfs mirror.
		return fmt.Errorf("create modeled auxiliary device: %w", err)
	}
	if err := os.WriteFile(filepath.Join(deviceDriver, "unbind"), nil, 0o644); err != nil { // #nosec G306,G703 -- The fixed unbind control belongs to the generated auxiliary device; public reads and root-only writes match sysfs.
		return fmt.Errorf("create modeled auxiliary unbind control: %w", err)
	}
	if err := os.WriteFile(filepath.Join(deviceDirectory, "sfnum"), []byte(strconv.Itoa(number)+"\n"), 0o444); err != nil { // #nosec G306,G703 -- The fixed sfnum attribute belongs to the generated auxiliary device and is public hardware identity.
		return fmt.Errorf("write modeled auxiliary SF number: %w", err)
	}
	rdmaDevice := fmt.Sprintf("rxe%d", number)
	if err := os.MkdirAll(filepath.Join(deviceDirectory, "infiniband", rdmaDevice), 0o755); err != nil { // #nosec G301,G703 -- The RDMA directory is generated from the SF number under the boot-service sysfs mirror, with sysfs traversal permissions.
		return fmt.Errorf("link modeled auxiliary RDMA device: %w", err)
	}
	netDirectory := filepath.Join(deviceDirectory, "net")
	if err := os.MkdirAll(netDirectory, 0o755); err != nil { // #nosec G301,G703 -- The fixed net directory belongs to a generated auxiliary device and mirrors sysfs traversal permissions.
		return fmt.Errorf("create modeled auxiliary net directory: %w", err)
	}
	staleRepresentorLink := filepath.Join(netDirectory, fmt.Sprintf("pf0sf%d", number))
	if staleRepresentorLink != filepath.Join(netDirectory, netdev) {
		if err := os.Remove(staleRepresentorLink); err != nil && !errors.Is(err, os.ErrNotExist) { // #nosec G703 -- Only the generated legacy SF representor link under its auxiliary device is removed.
			return fmt.Errorf("remove representor from auxiliary function netdevs: %w", err)
		}
	}
	netLink := filepath.Join(netDirectory, netdev)
	if err := os.Remove(netLink); err != nil && !errors.Is(err, os.ErrNotExist) { // #nosec G703 -- Only the generated SF endpoint link under its auxiliary device is replaced.
		return fmt.Errorf("replace modeled auxiliary net link: %w", err)
	}
	if err := os.Symlink(filepath.Join("/sys/class/net", netdev), netLink); err != nil {
		return fmt.Errorf("link modeled auxiliary net device: %w", err)
	}
	auxiliaryDevices := filepath.Join(root, "auxiliary", "devices")
	if err := os.MkdirAll(auxiliaryDevices, 0o755); err != nil { // #nosec G301 -- The fixed modeled auxiliary bus directory needs public traversal for device discovery.
		return fmt.Errorf("create modeled auxiliary bus: %w", err)
	}
	busLink := filepath.Join(auxiliaryDevices, auxiliary)
	if err := os.RemoveAll(busLink); err != nil { // #nosec G703 -- Only the generated auxiliary-device link beneath the boot-service sysfs mirror is replaced.
		return fmt.Errorf("replace modeled auxiliary bus link: %w", err)
	}
	if err := os.Symlink(filepath.Join("/sys/bus/pci/devices", device, auxiliary), busLink); err != nil {
		return fmt.Errorf("link modeled auxiliary bus device: %w", err)
	}
	return nil
}

func runCommand(name string, args ...string) error {
	command := exec.Command(name, args...) // #nosec G204,G702 -- Callers select fixed system utilities and pass operator-selected device arguments directly without a shell.
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, output)
	}
	return nil
}

func mountBind(source, target string) error {
	return unix.Mount(source, target, "", unix.MS_BIND|unix.MS_REC, "")
}

func pinBindMount(target string) error {
	return unix.Mount(target, target, "", unix.MS_BIND, "")
}

func trustValue(trusted bool) string {
	if trusted {
		return "on"
	}
	return "off"
}
