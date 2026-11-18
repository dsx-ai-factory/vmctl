// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stackbundle

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/NVIDIA/vmctl/internal/devicecore/transport"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/identifier"
)

// Device keeps shared storage once per logical device. Execution state belongs
// to each attachment's QEMU stream. Policies are private launch credentials and
// are included only in the owner-only checkpoint, never inspection output.
type Device struct {
	Directories []string                    `json:"directories,omitempty"`
	Spec        domain.VirtualDevice        `json:"spec"`
	Policies    map[string]transport.Config `json:"policies"`
	Files       map[string]File             `json:"files"`
}

func (s Service) collectDevices(ctx context.Context, b *Bundle) error {
	all, err := s.Store.ListDevices(ctx)
	if err != nil {
		return err
	}
	members := map[string]bool{}
	for _, m := range b.Machines {
		members[m.Spec.ID] = true
	}
	b.Devices = map[string]Device{}
	for _, d := range all {
		if !b.ownsStack(d.Stack) {
			continue
		}
		if d.Phase != "ready" || d.LifecycleEpoch == "" {
			return failure("checkpoint device lifecycle authority is unavailable", fmt.Errorf("device %s: repair legacy checkpoint metadata before retrying", d.Name))
		}
		if !validName(b.deviceKey(d.Stack, d.Name)) {
			return failure("checkpoint device name is invalid", fmt.Errorf("device %s", d.Name))
		}
		chunk := Device{Spec: d, Policies: map[string]transport.Config{}, Files: map[string]File{}}
		bindings := map[string]bool{}
		for _, p := range d.Ports {
			bindings[p.BindingID] = true
		}
		for _, p := range d.Ports {
			if p.Policy.PeerID != "" && !bindings[p.Policy.PeerID] {
				return failure("checkpoint does not support external device peers", fmt.Errorf("device %s, port %s", d.Name, p.Name))
			}
			if p.Offer != "" || (p.MachineID != "" && !members[p.MachineID]) {
				return failure("checkpoint requires stack-local device attachments", fmt.Errorf("device %s, port %s", d.Name, p.Name))
			}
			chunk.Policies[p.Name] = p.Policy
		}
		b.Devices[b.deviceKey(d.Stack, d.Name)] = chunk
	}
	for _, m := range b.Machines {
		for _, a := range m.Spec.Devices {
			d, ok := b.Devices[b.deviceKey(m.Spec.Stack, a.Source)]
			if !ok || d.Spec.ID != a.DeviceID {
				return failure("checkpoint device ownership is invalid", fmt.Errorf("machine %s, device %s", m.Spec.Name, a.Name))
			}
		}
	}
	return nil
}

func (s Service) captureDevices(ctx context.Context, b *Bundle, staging string, machines []domain.Machine) error {
	for _, m := range machines {
		if len(m.Devices) == 0 {
			continue
		}
		runtime, ok := s.Runtime.(interface {
			FreezeDevices(context.Context, domain.Machine) error
		})
		if !ok {
			return failure("native device freeze is unavailable", nil)
		}
		if err := runtime.FreezeDevices(ctx, m); err != nil {
			return err
		}
	}
	for name, chunk := range b.Devices {
		base := filepath.Join(b.Stack.Name, ".devices", name)
		dir := filepath.Join(staging, base)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		add := func(key, source string) error {
			target := filepath.Join(dir, key)
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err := copyFile(ctx, source, target); err != nil {
				return err
			}
			f, err := describeFile(ctx, staging, filepath.Join(base, key))
			if err != nil {
				return err
			}
			chunk.Files[key] = f
			return nil
		}
		if err := add("library.so", chunk.Spec.Library); err != nil {
			return failure("device library cannot be captured", err)
		}
		source := filepath.Join(s.Store.Dir(), "devices", chunk.Spec.ID, "files")
		if chunk.Spec.Descriptor.Filesystem {
			if err := filepath.WalkDir(source, func(path string, e fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if e.Type()&os.ModeSymlink != 0 {
					return failure("device checkpoint does not support symlinks", fmt.Errorf("device %s", name))
				}
				rel, err := filepath.Rel(source, path)
				if err != nil {
					return err
				}
				if e.IsDir() {
					chunk.Directories = append(chunk.Directories, filepath.Join("files", rel))
					return os.MkdirAll(filepath.Join(dir, "files", rel), 0700)
				}
				return add(filepath.Join("files", rel), path)
			}); err != nil {
				return err
			}
		}
		if err := syncDir(dir); err != nil {
			return err
		}
		b.Devices[name] = chunk
	}
	return nil
}

func validateDeviceChunks(b Bundle, check func(File) error) error {
	ids := map[string]bool{}
	for name, d := range b.Devices {
		if !validName(name) || name != b.deviceKey(d.Spec.Stack, d.Spec.Name) || !validName(d.Spec.ID) || ids[d.Spec.ID] || !b.ownsStack(d.Spec.Stack) {
			return failure("bundle device identity is invalid", nil)
		}
		ids[d.Spec.ID] = true
		if _, ok := d.Files["library.so"]; !ok {
			return failure("bundle device library is missing", nil)
		}
		for _, directory := range d.Directories {
			if directory != "files" && (!filepath.IsLocal(directory) || !strings.HasPrefix(directory, "files/")) {
				return failure("bundle device directory path is invalid", nil)
			}
		}
		for key, file := range d.Files {
			if !filepath.IsLocal(key) || file.Path != filepath.Join(b.Stack.Name, ".devices", name, key) {
				return failure("bundle device chunk path is invalid", nil)
			}
			if err := check(file); err != nil {
				return failure("bundle device chunk cannot be verified", err)
			}
		}
		for _, p := range d.Spec.Ports {
			if _, ok := d.Policies[p.Name]; !ok {
				return failure("bundle device launch policy is missing", fmt.Errorf("device %s, port %s", name, p.Name))
			}
		}
	}
	for _, m := range b.Machines {
		for _, a := range m.Spec.Devices {
			d, ok := b.Devices[b.deviceKey(m.Spec.Stack, a.Source)]
			if !ok || d.Spec.ID != a.DeviceID {
				return failure("bundle machine device is missing", nil)
			}
		}
	}
	return nil
}

func (s Service) checkDeviceConflicts(ctx context.Context, b Bundle) error {
	all, err := s.Store.ListDevices(ctx)
	if err != nil {
		return err
	}
	for _, d := range b.Devices {
		for _, existing := range all {
			if existing.ID == d.Spec.ID || existing.Name == d.Spec.Name {
				return failure("restore device identity is already in use", identifier.ErrAmbiguous)
			}
		}
		if _, err := os.Lstat(filepath.Join(s.Store.Dir(), "devices", d.Spec.ID)); !errors.Is(err, os.ErrNotExist) {
			return failure("restore device storage already exists", err)
		}
	}
	return nil
}

func (s Service) restoreDevices(ctx context.Context, b Bundle, root *os.Root) error {
	return s.restoreDevicesWithLibraries(ctx, b, root, nil)
}

func (s Service) restoreDevicesWithLibraries(ctx context.Context, b Bundle, root *os.Root, libraries map[string]string) (resultErr error) {
	for deviceKey, chunk := range b.Devices {
		d := chunk.Spec
		dir := filepath.Join(s.Store.Dir(), "devices", d.ID)
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
		registered := false
		defer func() {
			if !registered {
				resultErr = errors.Join(resultErr, os.RemoveAll(dir))
			}
		}()
		for _, name := range chunk.Directories {
			if err := os.MkdirAll(filepath.Join(dir, name), 0700); err != nil {
				return err
			}
		}
		for key, file := range chunk.Files {
			target := filepath.Join(dir, key)
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if replacement := libraries[deviceKey]; key == "library.so" && replacement != "" {
				if err := copyFile(ctx, replacement, target); err != nil {
					return err
				}
			} else if err := copyChunk(ctx, root, file, target); err != nil {
				return err
			}
		}
		if d.Descriptor.Filesystem {
			if err := os.MkdirAll(filepath.Join(dir, "files"), 0700); err != nil {
				return err
			}
		}
		d.Library = filepath.Join(dir, "library.so")
		for i := range d.Ports {
			d.Ports[i].Policy = chunk.Policies[d.Ports[i].Name]
		}
		if err := s.Store.AddDevice(ctx, d); err != nil {
			return err
		}
		registered = true
	}
	return nil
}

// Catalog device names may be qualified by their stack; bundle keys are local.
func deviceChunkName(stack, name string) string { return strings.TrimPrefix(name, stack+"/") }
