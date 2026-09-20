// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// hardware-init presents the sysfs and MST firmware boundaries that BlueField
// software expects while retaining real Linux netdevs for the dataplane.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

const (
	defaultSysfsRoot   = "/run/nico-local-hardware-sysfs"
	defaultMSTRoot     = "/dev/mst"
	physicalDevice     = "0000:03:00.0"
	blueField3ID       = "0xa2dc\n"
	mellanoxVendorID   = "0x15b3\n"
	ethernetClassID    = "0x020000\n"
	blueField3Modalias = "pci:v000015B3d0000A2DCsv000015B3sd0000A2DCbc02sc00i00\n"
)

func main() {
	if err := run(os.Getenv); err != nil {
		log.Printf("hardware-init: %v", err)
		os.Exit(1)
	}
}

func run(getenv func(string) string) error {
	if _, err := os.Stat("/sys/class/net/p0"); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("inspect physical DPU port p0: %w", err)
	}
	physicalP0, err := filepath.EvalSymlinks("/sys/class/net/p0")
	if err != nil {
		return fmt.Errorf("resolve physical p0 sysfs directory: %w", err)
	}
	if err := detachModeledSysfs(physicalP0, unix.Unmount); err != nil {
		return err
	}
	root := getenv("NICO_LOCAL_HARDWARE_SYSFS_ROOT")
	if root == "" {
		root = defaultSysfsRoot
	}
	stateDirectory := getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if stateDirectory == "" {
		stateDirectory = hardwarestate.DefaultDirectory
	}
	if err := validatePersistedSFState(stateDirectory); err != nil {
		return err
	}
	mstRoot := getenv("NICO_LOCAL_HARDWARE_MST_ROOT")
	if mstRoot == "" {
		mstRoot = defaultMSTRoot
	}
	if err := createMSTDevice(mstRoot, getenv("DPU_FACTORY_MAC")); err != nil {
		return err
	}
	if err := prepareP0(root); err != nil {
		return err
	}
	if err := preparePCIDevices(root, getenv("DPU_SERIAL")); err != nil {
		return err
	}
	if err := prepareAuxiliaryBus(root); err != nil {
		return err
	}
	return nil
}

func validatePersistedSFState(directory string) error {
	_, err := hardwarestate.LoadSFs(directory)
	return err
}

func detachModeledSysfs(physicalP0 string, unmount func(string, int) error) error {
	targets := []string{
		physicalP0,
		"/sys/bus/auxiliary/drivers",
		"/sys/bus/auxiliary/devices",
		"/sys/bus/pci/devices",
	}
	for _, target := range targets {
		if err := unmount(target, 0); err != nil &&
			!errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("detach modeled sysfs at %s: %w", target, err)
		}
	}
	return nil
}

func createMSTDevice(root, factoryMAC string) error {
	mac, err := net.ParseMAC(strings.TrimSpace(factoryMAC))
	if err != nil || len(mac) != 6 {
		return fmt.Errorf("invalid DPU factory MAC %q", factoryMAC)
	}
	if err := os.MkdirAll(root, 0o755); err != nil { // #nosec G301 -- Modeled MST discovery must be traversable by device consumers; only root can write the directory.
		return fmt.Errorf("create modeled MST directory: %w", err)
	}
	device := filepath.Join(root, "mt41692_pciconf0")
	if err := os.WriteFile(device, []byte(mac.String()+"\n"), 0o600); err != nil {
		return fmt.Errorf("write modeled MST firmware state: %w", err)
	}
	return nil
}

func restorePhysicalP0(command func(string, ...string) error) error {
	// Networkd rejects the modeled sysfs filesystem. First-boot setup raises
	// this real link explicitly; restore it on later boots before overlaying
	// sysfs so native DPF services still have a working physical uplink.
	if err := command("ip", "link", "set", "dev", "p0", "up"); err != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "Cannot restore the physical DPU uplink",
			Fields: []diagnostic.Field{{Label: "interface", Value: "p0"}}, Cause: err,
		}
	}
	return nil
}

func prepareP0(root string) error {
	if err := restorePhysicalP0(func(name string, args ...string) error {
		return subprocess.Run(context.Background(), subprocess.Spec{
			Operation: "restore physical DPU uplink", Executable: name, Arguments: args, CaptureOutput: true,
		})
	}); err != nil {
		return err
	}
	p0 := filepath.Join(root, "p0")
	if err := os.RemoveAll(p0); err != nil {
		return fmt.Errorf("reset modeled p0 sysfs: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(p0, "smart_nic"), 0o755); err != nil { // #nosec G301 -- Modeled sysfs mirrors kernel read/traverse permissions for hardware discovery.
		return fmt.Errorf("create modeled p0 sysfs: %w", err)
	}
	for _, name := range []string{"address", "ifindex", "iflink", "mtu", "operstate", "type", "carrier", "dev_id", "dev_port"} {
		value, err := os.ReadFile(filepath.Join("/sys/class/net/p0", name)) // #nosec G304 -- The sysfs base is fixed and attribute names come from the literal list above.
		if err != nil {
			if netdevAttributeUnavailable(name, err) {
				continue
			}
			return fmt.Errorf("read p0 sysfs attribute %s: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(p0, name), value, 0o644); err != nil { // #nosec G306,G703 -- The base is the boot-service sysfs mirror and names are literal attributes; public reads match kernel sysfs.
			return fmt.Errorf("write modeled p0 sysfs attribute %s: %w", name, err)
		}
	}
	for name, value := range map[string]string{
		"phys_port_name": "p0\n",
		"phys_switch_id": "020000000001\n",
	} {
		if err := os.WriteFile(filepath.Join(p0, name), []byte(value), 0o644); err != nil { // #nosec G306 -- These fixed switch identity attributes intentionally have the same public-read permissions as sysfs.
			return fmt.Errorf("write modeled p0 sysfs attribute %s: %w", name, err)
		}
	}
	if err := os.Symlink("/sys/bus/pci/devices/"+physicalDevice, filepath.Join(p0, "device")); err != nil {
		return fmt.Errorf("create modeled p0 device link: %w", err)
	}
	resolved, err := filepath.EvalSymlinks("/sys/class/net/p0")
	if err != nil {
		return fmt.Errorf("resolve physical p0 sysfs directory: %w", err)
	}
	if err := unix.Mount(p0, resolved, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("attach modeled p0 sysfs: %w", err)
	}
	return nil
}

func netdevAttributeUnavailable(name string, err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		(name == "carrier" && errors.Is(err, unix.EINVAL))
}

func preparePCIDevices(root, serial string) error {
	source := filepath.Join(root, "pci", "devices")
	if err := mirrorSymlinkDirectory("/sys/bus/pci/devices", source); err != nil {
		return err
	}
	fakeDevice := filepath.Join(source, physicalDevice)
	if err := os.MkdirAll(filepath.Join(fakeDevice, "net"), 0o755); err != nil { // #nosec G301 -- Modeled PCI discovery directories must match kernel sysfs traversal permissions.
		return fmt.Errorf("create modeled BlueField PCI device: %w", err)
	}
	if err := writePCIIdentity(fakeDevice, serial); err != nil {
		return err
	}
	if err := os.Symlink("/sys/class/net/p0", filepath.Join(fakeDevice, "net", "p0")); err != nil {
		return fmt.Errorf("link modeled BlueField PCI device to p0: %w", err)
	}
	if err := unix.Mount(source, "/sys/bus/pci/devices", "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("attach modeled PCI devices: %w", err)
	}
	return nil
}

func writePCIIdentity(deviceDirectory, serial string) error {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return errors.New("DPU_SERIAL is required to model BlueField PCI VPD")
	}
	if len(serial) > 255 {
		return fmt.Errorf("DPU_SERIAL is too long for a PCI VPD SN record: %d bytes", len(serial))
	}
	for name, value := range map[string]string{
		"class":            ethernetClassID,
		"device":           blueField3ID,
		"modalias":         blueField3Modalias,
		"subsystem_device": blueField3ID,
		"subsystem_vendor": mellanoxVendorID,
		"vendor":           mellanoxVendorID,
	} {
		if err := os.WriteFile(filepath.Join(deviceDirectory, name), []byte(value), 0o444); err != nil { // #nosec G306 -- The fixed PCI identity attributes are intentionally readable by all device-discovery consumers.
			return fmt.Errorf("write modeled BlueField PCI %s: %w", name, err)
		}
	}
	if err := os.Symlink("/sys/bus/pci/drivers/mlx5_core", filepath.Join(deviceDirectory, "driver")); err != nil {
		return fmt.Errorf("link modeled BlueField PCI driver: %w", err)
	}
	recordLength := len(serial) + 3
	vpd := []byte{0x90, byte(recordLength), byte(recordLength >> 8), 'S', 'N', byte(len(serial))} // #nosec G115 -- The serial is limited to 255 bytes above; the record length is encoded as two little-endian bytes.
	vpd = append(vpd, serial...)
	vpd = append(vpd, 0x78)
	if err := os.WriteFile(filepath.Join(deviceDirectory, "vpd"), vpd, 0o444); err != nil { // #nosec G306 -- PCI VPD is public hardware identity, matching the kernel sysfs read-only permissions.
		return fmt.Errorf("write modeled BlueField PCI VPD: %w", err)
	}
	return nil
}

func prepareAuxiliaryBus(root string) error {
	devices := filepath.Join(root, "auxiliary", "devices")
	drivers := filepath.Join(root, "auxiliary", "drivers")
	if err := mirrorSymlinkDirectory("/sys/bus/auxiliary/devices", devices); err != nil {
		return err
	}
	if err := mirrorSymlinkDirectory("/sys/bus/auxiliary/drivers", drivers); err != nil {
		return err
	}
	driver := filepath.Join(drivers, "mlx5_core.sf")
	if err := prepareSFDriver(driver); err != nil {
		return err
	}
	for source, target := range map[string]string{
		devices: "/sys/bus/auxiliary/devices",
		drivers: "/sys/bus/auxiliary/drivers",
	} {
		if err := unix.Mount(source, target, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
			return fmt.Errorf("attach modeled auxiliary sysfs at %s: %w", target, err)
		}
	}
	return nil
}

func prepareSFDriver(driver string) error {
	// A loaded kernel driver is a directory under the bus, not a symlink to
	// /sys/devices. Mirroring it as a link back into that bus would loop after
	// the overlay is mounted. This one driver belongs to the hardware model;
	// replace only its mirror link, without writing to the real kernel control.
	info, err := os.Lstat(driver)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect modeled SF driver: %w", err)
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(driver); err != nil {
			return fmt.Errorf("remove modeled SF driver mirror link: %w", err)
		}
	}
	if err := os.MkdirAll(driver, 0o755); err != nil { // #nosec G301 -- The modeled auxiliary driver directory uses kernel sysfs traversal permissions.
		return fmt.Errorf("create modeled SF driver: %w", err)
	}
	if err := os.WriteFile(filepath.Join(driver, "bind"), nil, 0o644); err != nil { // #nosec G306 -- The modeled bind attribute is publicly readable but writable only by root, like sysfs.
		return fmt.Errorf("create modeled SF bind control: %w", err)
	}
	return nil
}

func mirrorSymlinkDirectory(original, mirror string) error {
	if err := os.RemoveAll(mirror); err != nil {
		return fmt.Errorf("reset modeled sysfs mirror %s: %w", mirror, err)
	}
	if err := os.MkdirAll(mirror, 0o755); err != nil { // #nosec G301 -- The boot-service mirror reproduces public kernel sysfs discovery directories.
		return fmt.Errorf("create modeled sysfs mirror %s: %w", mirror, err)
	}
	entries, err := os.ReadDir(original)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read sysfs directory %s: %w", original, err)
	}
	for _, entry := range entries {
		resolved, err := filepath.EvalSymlinks(filepath.Join(original, entry.Name()))
		if err != nil {
			return fmt.Errorf("resolve sysfs entry %s: %w", entry.Name(), err)
		}
		if !strings.HasPrefix(resolved, "/sys/") {
			return fmt.Errorf("sysfs entry %s resolved outside sysfs", entry.Name())
		}
		if err := os.Symlink(resolved, filepath.Join(mirror, entry.Name())); err != nil {
			return fmt.Errorf("mirror sysfs entry %s: %w", entry.Name(), err)
		}
	}
	return nil
}
