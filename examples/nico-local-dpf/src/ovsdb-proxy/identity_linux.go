// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type linkIdentity struct{ name, alias, kind string }

var vfName = regexp.MustCompile(`^pf([01])vf(0|[1-9][0-9]?|1[01][0-9]|12[0-7])$`)

func ownedVF(link linkIdentity) bool {
	identity := vfName.FindStringSubmatch(link.name)
	if len(identity) != 3 || link.kind != "veth" {
		return false
	}
	parts := strings.Split(link.alias, ":")
	return len(parts) == 5 && parts[0] == "nico-vf-link" && parts[1] == "dpu" &&
		parts[2] != "" && parts[3] == identity[1] && parts[4] == identity[2]
}

// Read the actual kernel identity, not the example's synthetic sysfs mount.
// hostNetwork puts this process in the same network namespace as SFC and OVS.
func modeledVF(name string) (bool, error) {
	return modeledVFAt("/sys/class/net", name)
}

func modeledVFAt(root, name string) (bool, error) {
	if name == "p0" || name == "p1" {
		return nativeUplink(root, name)
	}
	if sfName.MatchString(name) {
		return nativeSF(root, name)
	}
	if !strings.HasPrefix(name, "pf") || !strings.Contains(name, "vf") {
		return false, nil
	}
	rib, err := syscall.NetlinkRIB(syscall.RTM_GETLINK, syscall.AF_UNSPEC)
	if err != nil {
		return false, failure("Cannot read kernel VF identity", name, err)
	}
	messages, err := syscall.ParseNetlinkMessage(rib)
	if err != nil {
		return false, failure("Cannot decode kernel VF identities", name, err)
	}
	for _, message := range messages {
		if message.Header.Type != syscall.RTM_NEWLINK {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(&message)
		if err != nil {
			return false, failure("Cannot decode kernel VF attributes", name, err)
		}
		link := linkIdentity{}
		for _, attr := range attrs {
			switch attr.Attr.Type & ^uint16(unix.NLA_F_NESTED|unix.NLA_F_NET_BYTEORDER) {
			case unix.IFLA_IFNAME:
				link.name = strings.TrimRight(string(attr.Value), "\x00")
			case unix.IFLA_IFALIAS:
				link.alias = strings.TrimRight(string(attr.Value), "\x00")
			case unix.IFLA_LINKINFO:
				link.kind, err = linkKind(attr.Value)
				if err != nil {
					return false, failure("Cannot decode kernel VF link kind", name, err)
				}
			}
		}
		if link.name == name {
			return ownedVF(link), nil
		}
	}
	return false, nil // Missing/foreign hardware remains the native driver's concern.
}

func linkKind(data []byte) (string, error) {
	for len(data) > 0 {
		if len(data) < unix.SizeofRtAttr {
			return "", syscall.EINVAL
		}
		size := int(binary.NativeEndian.Uint16(data[:2]))
		kind := binary.NativeEndian.Uint16(data[2:4]) & ^uint16(unix.NLA_F_NESTED|unix.NLA_F_NET_BYTEORDER)
		if size < unix.SizeofRtAttr || size > len(data) {
			return "", syscall.EINVAL
		}
		if kind == unix.IFLA_INFO_KIND {
			return strings.TrimRight(string(data[unix.SizeofRtAttr:size]), "\x00"), nil
		}
		aligned := (size + unix.RTA_ALIGNTO - 1) & ^(unix.RTA_ALIGNTO - 1)
		if aligned > len(data) {
			return "", syscall.EINVAL
		}
		data = data[aligned:]
	}
	return "", nil
}

// Native uplinks are Linux ports in the software-forwarding flavor. Verify
// driver and physical-port identity; a similarly named virtio device is foreign.
func nativeUplink(root, name string) (bool, error) {
	if name != "p0" && name != "p1" {
		return false, nil
	}
	path := filepath.Join(root, name)
	driver, err := os.Readlink(filepath.Join(path, "device/driver"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, failure("Cannot inspect native uplink driver", name, err)
	}
	if filepath.Base(driver) != "mlx5_core" {
		return false, nil
	}
	port, err := os.ReadFile(filepath.Join(path, "phys_port_name")) // #nosec G304 -- The sysfs root is caller-controlled; name is restricted to p0 or p1 and the attribute is fixed.
	if err != nil {
		return false, failure("Cannot read native uplink port identity", name, err)
	}
	// Each emulated PF exposes physical port zero; OS naming distinguishes
	// the two PFs as p0 and p1. Representor identities must still be rejected.
	physical := strings.TrimSpace(string(port))
	return physical == "p0" || physical == "p1", nil
}

// SFC uses the PCI bus/function and physical SF identity in its port name.
// Find the representor by that identity even before udev finishes renaming it.
// Keep the requested OVS name: udev supplies that Linux name, and SFC/HBN use
// it in subsequent queries. OVS retries opening system netdevs as they appear.
var sfName = regexp.MustCompile(`^en([0-9]+)f([0-7])pf([01])sf(0|[1-9][0-9]*)$`)
var pciParent = regexp.MustCompile(`^0000:([0-9a-f]{2}):00\.([0-7])$`)

func nativeSF(root, name string) (bool, error) {
	identity := sfName.FindStringSubmatch(name)
	if identity == nil {
		return false, nil
	}
	bus, err := strconv.ParseUint(identity[1], 10, 8)
	if err != nil {
		return false, failure("Cannot decode SF PCI bus", name, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, failure("Cannot inspect SF interfaces", name, err)
	}
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		driver, err := os.Readlink(filepath.Join(path, "device/driver"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, failure("Cannot inspect SF driver", entry.Name(), err)
		}
		if filepath.Base(driver) != "mlx5_core" {
			continue
		}
		device, err := filepath.EvalSymlinks(filepath.Join(path, "device"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, failure("Cannot inspect SF PCI parent", entry.Name(), err)
		}
		parent := pciParent.FindStringSubmatch(filepath.Base(device))
		if parent == nil || parent[2] != identity[2] {
			continue
		}
		parentBus, err := strconv.ParseUint(parent[1], 16, 8)
		if err != nil {
			return false, failure("Cannot decode SF PCI parent", entry.Name(), err)
		}
		if parentBus != bus {
			continue
		}
		port, err := os.ReadFile(filepath.Join(path, "phys_port_name")) // #nosec G304 -- The sysfs root is caller-controlled; interface names come from ReadDir and the attribute is fixed.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, failure("Cannot read SF port identity", entry.Name(), err)
		}
		if strings.TrimSpace(string(port)) == "pf"+identity[3]+"sf"+identity[4] {
			return true, nil
		}
	}
	return false, nil
}
