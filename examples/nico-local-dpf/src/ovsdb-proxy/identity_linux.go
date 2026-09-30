// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"regexp"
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
	if name == "p0" || name == "p1" {
		return nativeUplink("/sys/class/net", name)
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
	port, err := os.ReadFile(filepath.Join(path, "phys_port_name"))
	if err != nil {
		return false, failure("Cannot read native uplink port identity", name, err)
	}
	// Each emulated PF exposes physical port zero; OS naming distinguishes
	// the two PFs as p0 and p1. Representor identities must still be rejected.
	physical := strings.TrimSpace(string(port))
	return physical == "p0" || physical == "p1", nil
}
