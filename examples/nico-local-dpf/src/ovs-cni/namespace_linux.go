// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/plugins/pkg/ns"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// Physical SFs outlive pod namespaces; veths do not. One namespace pin per SF
// supplies that hardware lifetime without a daemon. State and locks live in
// /run: a DPU reboot destroys the devices and pins together. A failed ADD/DEL
// retains its pin for DEL to retry; never release a still-allocated endpoint.
type sfNamespace struct {
	Owner       string `json:"owner"`
	Device      string `json:"device"`
	Endpoint    string `json:"endpoint"`
	Identity    string `json:"identity"`
	Representor string `json:"representor"`
	RepIndex    int    `json:"representor_index"`
}

func sfOwner(args *skel.CmdArgs) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(args.ContainerID+"\x00"+args.IfName)))
}

func adaptSFCall(command string, args *skel.CmdArgs, modeled deviceProbe, next func(*skel.CmdArgs) error, root string) error {
	isModeled := false
	return adaptCall(command, args, func(id string) (bool, error) {
		var err error
		isModeled, err = modeled(id)
		return isModeled, err
	}, func(adapted *skel.CmdArgs) error {
		if command != "DEL" && !(command == "ADD" && isModeled) {
			return next(adapted)
		}
		var device string
		if command == "ADD" {
			var conf struct {
				DeviceID string `json:"deviceID"`
			}
			if err := json.Unmarshal(adapted.StdinData, &conf); err != nil {
				return failure(diagnostic.CodeInvalidInput, "Cannot decode modeled SF attachment", err)
			}
			device = conf.DeviceID
		} else {
			// DEL may omit deviceID and the original namespace. Ownership was
			// recorded before native ADD; do not rediscover vanished hardware.
			entries, err := os.ReadDir(root)
			if errors.Is(err, os.ErrNotExist) {
				return next(adapted)
			}
			if err != nil {
				return failure(diagnostic.CodeUnavailable, "Cannot inspect SF namespace pins", err)
			}
			for _, entry := range entries {
				if !strings.HasSuffix(entry.Name(), ".json") {
					continue
				}
				record, err := loadSFNamespace(filepath.Join(root, entry.Name()))
				if err != nil {
					return err
				}
				if record != nil && record.Owner == sfOwner(adapted) {
					device = record.Device
					break
				}
			}
			if device == "" {
				// After a reboot the old pin is gone but native CNI's cache
				// survives. Resolve it before allowing a late DEL to reach an
				// SF that now has a different owner, even when DEL omits deviceID.
				device, err = cachedSFDevice(adapted)
				if err != nil {
					return err
				}
				if device == "" {
					return next(adapted)
				}
				// Take the lock even if no pin is visible yet: ADD may be
				// publishing a new owner concurrently.
			}
		}
		return withSFNamespace(root, device, command, adapted, next)
	})
}

func loadSFNamespace(path string) (*sfNamespace, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, failure(diagnostic.CodeUnavailable, "Cannot read SF namespace ownership", err)
	}
	var record sfNamespace
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, failure(diagnostic.CodeCorrupt, "Cannot decode SF namespace ownership", err)
	}
	return &record, nil
}

func withSFNamespace(root, device, command string, args *skel.CmdArgs, next func(*skel.CmdArgs) error) (result error) {
	if filepath.Base(device) != device || !strings.HasPrefix(device, "mlx5_core.sf.") {
		return failure(diagnostic.CodeCorrupt, "Invalid device in SF namespace ownership", nil)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot create SF namespace pin directory", err)
	}
	base := filepath.Join(root, device)
	// Keep the lock inode stable across cleanup/reallocation. The number of
	// lock files is bounded by the hardware's SF count, not pod churn.
	lock, err := os.OpenFile(base+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot open SF namespace lock", err)
	}
	defer func() {
		if err := lock.Close(); err != nil {
			result = errors.Join(result, failure(diagnostic.CodeUnavailable, "Cannot close SF namespace lock", err))
		}
	}()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot lock SF namespace ownership", err)
	}
	record, err := loadSFNamespace(base + ".json")
	if err != nil {
		return err
	}
	if record != nil && record.Owner != sfOwner(args) {
		if command == "DEL" {
			// A concurrent DEL already completed and this SF was reallocated.
			// Do not let an old cleanup touch its new owner.
			return forgetSFCache(args)
		}
		return failure(diagnostic.CodeConflict, "Modeled SF is still owned by another attachment", nil)
	}
	if command == "ADD" {
		if record == nil {
			record, err = describeSF(device, sfOwner(args))
			if err != nil {
				return err
			}
			data, err := json.Marshal(record)
			if err != nil {
				return failure(diagnostic.CodeInternal, "Cannot encode SF namespace ownership", err)
			}
			if err := os.WriteFile(base+".json.tmp", data, 0o600); err != nil {
				return failure(diagnostic.CodeUnavailable, "Cannot write SF namespace ownership", err)
			}
			if err := os.Rename(base+".json.tmp", base+".json"); err != nil {
				return failure(diagnostic.CodeUnavailable, "Cannot publish SF namespace ownership", err)
			}
		}
		if err := pinSFNamespace(args.Netns, base); err != nil {
			return err
		}
		if err := prepareSFPort(args, record); err != nil {
			return err
		}
		return next(args)
	}
	if record == nil {
		return next(args)
	}
	// Mimic hardware's automatic return when the pod namespace disappeared.
	// Leave normal detach to native CNI, including its original namespace path.
	home, err := record.atHome()
	if err != nil {
		var missing netlink.LinkNotFoundError
		if errors.As(err, &missing) {
			// Explicit hardware removal is different from pod teardown. Still
			// let native DEL clean its OVS state; never recreate the device or
			// suppress either the missing-hardware or native cleanup error.
			return errors.Join(next(args), err)
		}
		return err
	}
	adapted := *args
	if !home {
		pinned, err := os.Stat(base)
		if err != nil {
			return failure(diagnostic.CodeUnavailable, "Cannot inspect pinned SF namespace", err)
		}
		original, err := os.Stat(args.Netns)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return failure(diagnostic.CodeUnavailable, "Cannot inspect pod namespace", err)
		}
		if original == nil || !os.SameFile(original, pinned) {
			if err := record.returnHome(base); err != nil {
				return err
			}
			home = true
		}
	}
	if home {
		adapted.Netns = "" // Native DEL's hardware-already-returned path.
	}
	if err := next(&adapted); err != nil {
		return err // Preserve native failures and the pin for a retry.
	}
	home, err = record.atHome()
	if err != nil {
		return err
	}
	if !home {
		return failure(diagnostic.CodeConflict, "Native CNI cleanup left the modeled SF in its pod namespace", nil)
	}
	if err := unix.Unmount(base, 0); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
		return failure(diagnostic.CodeUnavailable, "Cannot release SF namespace pin", err)
	}
	if err := os.Remove(base); err != nil && !errors.Is(err, os.ErrNotExist) {
		return failure(diagnostic.CodeUnavailable, "Cannot remove SF namespace pin", err)
	}
	if err := os.Remove(base + ".json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return failure(diagnostic.CodeUnavailable, "Cannot remove SF namespace ownership", err)
	}
	return nil
}

func describeSF(device, owner string) (*sfNamespace, error) {
	number := strings.TrimPrefix(device, "mlx5_core.sf.")
	record := &sfNamespace{Owner: owner, Device: device, Endpoint: "sf" + number, Representor: "pf0sf" + number}
	rep, err := netlink.LinkByName(record.Representor)
	if err != nil {
		return nil, failure(diagnostic.CodeUnavailable, "Cannot inspect modeled SF representor", err)
	}
	record.RepIndex = rep.Attrs().Index
	endpoint, err := netlink.LinkByName(record.Endpoint)
	if err != nil {
		return nil, failure(diagnostic.CodeUnavailable, "Cannot inspect modeled SF endpoint", err)
	}
	if rep.Type() != "veth" || endpoint.Type() != "veth" || rep.Attrs().ParentIndex != endpoint.Attrs().Index || endpoint.Attrs().ParentIndex != record.RepIndex {
		return nil, failure(diagnostic.CodeConflict, "Modeled SF is not a connected veth pair", nil)
	}
	for _, name := range endpoint.Attrs().AltNames {
		if strings.HasPrefix(name, "nico-sf-") {
			record.Identity = name
			return record, nil
		}
	}
	return nil, failure(diagnostic.CodeConflict, "Modeled SF endpoint has no persistent hardware identity", nil)
}

func (s *sfNamespace) atHome() (bool, error) {
	rep, err := netlink.LinkByName(s.Representor)
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot inspect pinned SF representor", err)
	}
	if rep.Type() != "veth" || rep.Attrs().Index != s.RepIndex {
		return false, failure(diagnostic.CodeConflict, "Pinned SF representor was replaced", nil)
	}
	endpoint, err := netlink.LinkByName(s.Identity)
	if err != nil {
		var missing netlink.LinkNotFoundError
		if errors.As(err, &missing) {
			return false, nil // Still in its pinned pod namespace.
		}
		return false, failure(diagnostic.CodeUnavailable, "Cannot locate pinned SF endpoint", err)
	}
	if endpoint.Type() != "veth" || endpoint.Attrs().ParentIndex != s.RepIndex || rep.Attrs().ParentIndex != endpoint.Attrs().Index {
		return false, failure(diagnostic.CodeConflict, "Pinned SF endpoint is not its representor's peer", nil)
	}
	return true, nil
}

func (s *sfNamespace) returnHome(path string) (result error) {
	pinned, err := ns.GetNS(path)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot open pinned SF namespace", err)
	}
	defer func() {
		if err := pinned.Close(); err != nil {
			result = errors.Join(result, failure(diagnostic.CodeUnavailable, "Cannot close pinned SF namespace", err))
		}
	}()
	err = pinned.Do(func(host ns.NetNS) error {
		endpoint, err := netlink.LinkByName(s.Identity)
		if err != nil {
			return err
		}
		if endpoint.Type() != "veth" || endpoint.Attrs().ParentIndex != s.RepIndex {
			return failure(diagnostic.CodeConflict, "Pinned SF endpoint is not its representor's peer", nil)
		}
		if err := netlink.LinkSetDown(endpoint); err != nil {
			return err
		}
		if err := netlink.LinkSetName(endpoint, s.Endpoint); err != nil {
			return err
		}
		return netlink.LinkSetNsFd(endpoint, int(host.Fd()))
	})
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot return modeled SF to the DPU namespace", err)
	}
	return nil
}

func pinSFNamespace(source, target string) (result error) {
	namespace, err := ns.GetNS(source)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot open SF destination namespace", err)
	}
	defer func() {
		if err := namespace.Close(); err != nil {
			result = errors.Join(result, failure(diagnostic.CodeUnavailable, "Cannot close SF destination namespace", err))
		}
	}()
	file, err := os.OpenFile(target, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot create SF namespace pin", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			result = errors.Join(result, failure(diagnostic.CodeUnavailable, "Cannot close SF namespace pin", err))
		}
	}()
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(file.Fd()), &stat); err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot inspect SF namespace pin", err)
	}
	if stat.Type == unix.NSFS_MAGIC {
		a, err := file.Stat()
		if err != nil {
			return failure(diagnostic.CodeUnavailable, "Cannot inspect pinned namespace identity", err)
		}
		b, err := os.Stat(fmt.Sprintf("/proc/self/fd/%d", namespace.Fd()))
		if err != nil {
			return failure(diagnostic.CodeUnavailable, "Cannot inspect destination namespace identity", err)
		}
		if !os.SameFile(a, b) {
			return failure(diagnostic.CodeConflict, "SF attachment already pins a different namespace", nil)
		}
		return nil
	}
	if err := unix.Mount(fmt.Sprintf("/proc/self/fd/%d", namespace.Fd()), target, "", unix.MS_BIND, ""); err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot pin modeled SF namespace", err)
	}
	return nil
}
