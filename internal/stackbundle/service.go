// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

// Package stackbundle coordinates frozen execution and storage checkpoints.
package stackbundle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/NVIDIA/vmctl/internal/compress"
	"github.com/NVIDIA/vmctl/internal/identity"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/identifier"
	"github.com/NVIDIA/vmctl/internal/state"
)

const Version = 3

// SupportsVersion retains read support for legacy flattened checkpoints.
func SupportsVersion(version int) bool { return version == 1 || version == 2 || version == Version }

type Machine struct {
	BaseImage   string          `json:"base_image,omitempty"`
	Spec        domain.Machine  `json:"spec"`
	Accelerator string          `json:"accelerator"`
	QEMUVersion string          `json:"qemu_version"`
	Files       map[string]File `json:"files"`
}

type Bundle struct {
	SSHKey     *SnapshotKey             `json:"ssh_key,omitempty"`
	Protection *Protection              `json:"protection,omitempty"`
	StackYAML  *File                    `json:"stack_yaml,omitempty"`
	Devices    map[string]Device        `json:"devices,omitempty"`
	Version    int                      `json:"version"`
	Stack      domain.StackRegistration `json:"stack"`
	CreatedAt  time.Time                `json:"created_at"`
	Networks   []domain.Network         `json:"networks"`
	Machines   map[string]Machine       `json:"machines"`
}

type Runtime interface {
	CaptureDisk(context.Context, domain.Machine, string, string) error
	SaveExecution(context.Context, domain.Machine, string) error
	Version(context.Context, string) (string, error)
}

type Service struct {
	Disks           DiskImages
	Compression     compress.Settings
	WithClaims      func(context.Context, []string, func(context.Context) error) error
	Store           *state.Store
	Runtime         Runtime
	WithFrozen      func(context.Context, []string, func([]domain.Machine) error) error
	RestoreMachine  func(context.Context, string, string, string) error
	UnfreezeMachine func(context.Context, string) (domain.Machine, error)
}

func failure(summary string, err error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: err}
}

// Freeze publishes an unencrypted bundle, including its stack SSH identity,
// only after every chunk has been flushed and hashed. CLI capture requires an
// explicit --insecure opt-out to use this instead of FreezeProtected.
// On failure the private staging directory is retained: QEMU may still own an
// output after an uncertain timeout. No incomplete bundle is published.
func (s Service) Freeze(ctx context.Context, stack, output string) error {
	return s.freeze(ctx, stack, output)
}

func (s Service) freeze(ctx context.Context, stack, output string) (resultErr error) {
	if !validName(stack) || output == "" {
		return failure("stack and bundle output are required", nil)
	}
	output, err := filepath.Abs(output)
	if err != nil {
		return failure("bundle destination cannot be resolved", err)
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		return failure("bundle destination must not already exist", err)
	}
	// A stack teardown must never delete its checkpoint.
	relative, err := filepath.Rel(s.Store.Dir(), output)
	if err != nil {
		return failure("bundle destination cannot be checked", err)
	}
	if filepath.IsLocal(relative) {
		return failure("bundle destination must be outside the state directory", nil)
	}
	release, err := s.Store.ClaimStackOperation(ctx, stack)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, release()) }()
	if err := s.Store.CheckStackActive(ctx, stack); err != nil {
		return err
	}
	registration, err := s.Store.StackRegistration(ctx, stack)
	if err != nil {
		return err
	}
	all, err := s.Store.List(ctx)
	if err != nil {
		return err
	}
	bundle := Bundle{Version: Version, Stack: registration, CreatedAt: time.Now().UTC(), Machines: map[string]Machine{}}
	if registration.SSHKeyID != "" {
		key, err := s.Store.Key(ctx, registration.SSHKeyID)
		if err != nil {
			return err
		}
		bundle.SSHKey = &SnapshotKey{ID: key.ID, Seed: key.Seed}
	}
	parents := map[string]domain.Image{}
	var ids []string
	for _, machine := range all {
		if machine.Stack != stack {
			continue
		}
		if err := validateMachine(machine); err != nil {
			return err
		}
		if err := s.validateTPM(machine); err != nil {
			return err
		}
		version, err := s.Runtime.Version(ctx, machine.Arch)
		if err != nil {
			return err
		}
		parent, err := s.resolveBase(ctx, machine.BackingImageHash, machine.Arch)
		if err != nil {
			return failure("checkpoint requires the machine immutable base image: "+machine.Name, err)
		}
		parents[machine.Name] = parent
		bundle.Machines[machine.Name] = Machine{BaseImage: parent.Hash, Spec: machine, QEMUVersion: version, Files: map[string]File{}}
		ids = append(ids, machine.ID)
	}
	if len(ids) == 0 {
		return failure("stack has no machines to freeze", nil)
	}
	if err := bundle.validateSSHKey(); err != nil {
		return err
	}
	if err := s.collectDevices(ctx, &bundle); err != nil {
		return err
	}
	networks, err := s.Store.ListNetworks(ctx)
	if err != nil {
		return err
	}
	owned := map[string]bool{}
	for _, network := range networks {
		if network.Stack != stack {
			continue
		}
		network.NamespacePID = 0
		network.NamespaceProcessStartTime = 0
		network.NamespaceHostBootID = ""
		bundle.Networks = append(bundle.Networks, network)
		owned[network.ID] = true
	}
	links, err := s.Store.ListNetworkLinks(ctx)
	if err != nil {
		return err
	}
	for _, link := range links {
		if owned[link.NetworkID] {
			return failure("checkpoint does not support networks linked to host interfaces", nil)
		}
	}
	exports, err := s.Store.ListNetworkExports(ctx)
	if err != nil {
		return err
	}
	for _, export := range exports {
		if owned[export.NetworkID] {
			return failure("checkpoint does not support exported networks", nil)
		}
	}
	pairs, err := s.Store.ListNetworkPairs(ctx)
	if err != nil {
		return err
	}
	for _, pair := range pairs {
		if owned[pair.LocalNetworkID] {
			return failure("checkpoint does not support paired networks", nil)
		}
	}
	for _, machine := range bundle.Machines {
		for _, nic := range machine.Spec.NICs {
			if !owned[nic.NetworkID] {
				return failure("checkpoint requires stack-owned networks", fmt.Errorf("machine %s, network %s", machine.Spec.Name, nic.NetworkID))
			}
		}
	}
	staging, err := os.MkdirTemp(filepath.Dir(output), ".stack-freeze-")
	if err != nil {
		return failure("bundle staging directory cannot be created", err)
	}
	defer func() {
		if resultErr != nil {
			resultErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stack freeze did not publish a bundle", Fields: []diagnostic.Field{{Label: "stack", Value: stack}, {Label: "retained staging directory", Value: staging}}, Cause: resultErr}
		}
	}()
	if err := copyFile(ctx, registration.Source, filepath.Join(staging, "stack.yaml")); err != nil {
		return failure("stack YAML could not be included in the bundle", err)
	}
	yamlFile, err := describeFile(ctx, staging, "stack.yaml")
	if err != nil {
		return failure("stack YAML could not be verified", err)
	}
	if registration.SourceDigest != "" && registration.SourceDigest != "sha256:"+yamlFile.SHA256 {
		return failure("stack YAML differs from the deployed manifest", fmt.Errorf("stack %s: source %s", stack, registration.Source))
	}
	bundle.StackYAML = &yamlFile
	bundle.Stack.SourceDigest = "sha256:" + yamlFile.SHA256
	err = s.WithFrozen(ctx, ids, func(machines []domain.Machine) error {
		if err := s.captureDevices(ctx, &bundle, staging, machines); err != nil {
			return err
		}
		for _, frozen := range machines {
			if err := validateMachine(frozen); err != nil {
				return err
			}
			if err := s.validateTPM(frozen); err != nil {
				return err
			}
			chunk := bundle.Machines[frozen.Name]
			chunk.Accelerator = string(frozen.Runtime.Accelerator)
			chunk.Spec = frozen
			chunk.Spec.Runtime = nil
			base := filepath.Join(stack, frozen.Name)
			dir := filepath.Join(staging, base)
			if err := os.MkdirAll(dir, 0700); err != nil {
				return err
			}
			if err := s.captureOverlay(ctx, frozen, parents[frozen.Name], filepath.Join(dir, "disk.qcow2")); err != nil {
				return err
			}
			if err := s.canonicalizeOverlay(ctx, filepath.Join(dir, "disk.qcow2"), parents[frozen.Name]); err != nil {
				return err
			}
			if err := s.Runtime.SaveExecution(ctx, frozen, filepath.Join(dir, "execution.bin")); err != nil {
				return err
			}
			for _, name := range []string{"disk.qcow2", "execution.bin"} {
				if err := sealFile(filepath.Join(dir, name)); err != nil {
					return err
				}
				file, err := describeFile(ctx, staging, filepath.Join(base, name))
				if err != nil {
					return err
				}
				chunk.Files[name] = file
			}
			if frozen.ConfigDrivePath != "" {
				if err := copyFile(ctx, frozen.ConfigDrivePath, filepath.Join(dir, "config-drive.img")); err != nil {
					return err
				}
				file, err := describeFile(ctx, staging, filepath.Join(base, "config-drive.img"))
				if err != nil {
					return err
				}
				chunk.Files["config-drive.img"] = file
			}
			tpmDir := filepath.Join(s.Store.Dir(), "machines", frozen.ID, "tpm")
			if _, err := os.Stat(tpmDir); err == nil {
				if err := filepath.WalkDir(tpmDir, func(path string, entry fs.DirEntry, walkErr error) error {
					if walkErr != nil {
						return walkErr
					}
					rel, err := filepath.Rel(tpmDir, path)
					if err != nil {
						return err
					}
					if entry.IsDir() {
						return os.MkdirAll(filepath.Join(dir, "tpm", rel), 0700)
					}
					name := filepath.Join("tpm", rel)
					if err := copyFile(ctx, path, filepath.Join(dir, name)); err != nil {
						return err
					}
					file, err := describeFile(ctx, staging, filepath.Join(base, name))
					if err != nil {
						return err
					}
					chunk.Files[name] = file
					return nil
				}); err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			bundle.Machines[frozen.Name] = chunk
			if err := syncDir(dir); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return failure("bundle manifest cannot be encoded", err)
	}
	manifest := filepath.Join(staging, "bundle.json")
	if err := os.WriteFile(manifest, data, 0600); err != nil {
		return failure("bundle manifest cannot be written", err)
	}
	f, err := os.OpenFile(manifest, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := syncDir(staging); err != nil {
		return err
	}
	if err := syncDir(filepath.Join(staging, stack)); err != nil {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, staging, unix.AT_FDCWD, output, unix.RENAME_NOREPLACE); err != nil {
		return failure("bundle cannot be published", err)
	}
	return syncDir(filepath.Dir(output))
}

func validateMachine(m domain.Machine) error {
	if !validName(m.Name) || !validName(m.ID) || m.Name == ".devices" || len(m.Volumes) != 0 || m.DiskPath == "" {
		return failure("machine configuration cannot be checkpointed", fmt.Errorf("machine %s: requires a root disk and no attached volumes", m.Name))
	}
	for _, a := range m.Devices {
		if p, ok := a.Descriptor.Ports[a.Port]; !ok || (!p.Chip && !p.Checkpoint) {
			return failure("native device does not support checkpoints", fmt.Errorf("machine %s, attachment %s", m.Name, a.Name))
		}
	}
	return nil
}

func Read(ctx context.Context, directory string) (Bundle, error) {
	return readBundleManifest(ctx, directory, func(file File) error {
		actual, err := describeFile(ctx, directory, file.Path)
		if err != nil {
			return err
		}
		if actual != file {
			return failure("bundle chunk checksum or size does not match", fmt.Errorf("%s", file.Path))
		}
		return nil
	})
}

// readBundleManifest validates metadata without reading asset contents when verify
// is nil. Streaming consumers must verify every asset before publishing output.
func readBundleManifest(ctx context.Context, directory string, verify func(File) error) (_ Bundle, resultErr error) {
	files := map[string]File{}
	check := func(file File) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := validateFileDescriptor(file); err != nil {
			return err
		}
		if previous, ok := files[file.Path]; ok && previous != file {
			return failure("bundle file descriptors conflict", fmt.Errorf("%s", file.Path))
		}
		files[file.Path] = file
		if verify != nil {
			return verify(file)
		}
		return nil
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return Bundle{}, failure("bundle cannot be opened", err)
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	data, err := root.ReadFile("bundle.json")
	if err != nil {
		return Bundle{}, failure("bundle manifest cannot be read", err)
	}
	var b Bundle
	if err := json.Unmarshal(data, &b); err != nil {
		return b, failure("bundle manifest is invalid", err)
	}
	if b.Protection != nil {
		if err := b.ValidateProtection(); err != nil {
			return b, err
		}
		if err := check(b.Protection.Payload); err != nil {
			return b, err
		}
		return b, nil
	}
	if !SupportsVersion(b.Version) || !validName(b.Stack.Name) || len(b.Machines) == 0 {
		return b, failure("bundle version or stack identity is invalid", nil)
	}
	if b.StackYAML != nil {
		if b.StackYAML.Path != "stack.yaml" {
			return b, failure("bundle stack YAML path is invalid", nil)
		}
		if err := check(*b.StackYAML); err != nil {
			return b, failure("bundle stack YAML cannot be verified", err)
		}
		if b.Stack.SourceDigest != "sha256:"+b.StackYAML.SHA256 {
			return b, failure("bundle stack YAML checksum or size does not match", nil)
		}
	}
	if err := b.validateSSHKey(); err != nil {
		return b, err
	}
	ids := map[string]bool{}
	for name, m := range b.Machines {
		if name != m.Spec.Name || m.Spec.Stack != b.Stack.Name || ids[m.Spec.ID] {
			return b, failure("bundle machine identity is invalid", nil)
		}
		if m.BaseImage != "" {
			if b.Version < 2 || !validBaseHash(m.BaseImage) || m.Spec.BackingImageHash != m.BaseImage {
				return b, failure("bundle base image identity is invalid", fmt.Errorf("machine %s", name))
			}
		}
		ids[m.Spec.ID] = true
		if err := validateMachine(m.Spec); err != nil {
			return b, err
		}
		requiredFiles := []string{"disk.qcow2", "execution.bin"}
		if m.Spec.TPM {
			requiredFiles = append(requiredFiles, "tpm/tpm2-00.permall", "tpm/vmctl-manufactured.json")
		}
		for _, required := range requiredFiles {
			if _, ok := m.Files[required]; !ok {
				return b, failure("bundle is missing a required machine chunk", fmt.Errorf("%s: %s", name, required))
			}
		}
		for key, file := range m.Files {
			if !filepath.IsLocal(key) || file.Path != filepath.Join(b.Stack.Name, name, key) {
				return b, failure("bundle chunk path is invalid", nil)
			}
			if err := check(file); err != nil {
				return b, failure("bundle chunk cannot be verified", err)
			}
		}
	}
	if err := validateDeviceChunks(b, check); err != nil {
		return b, err
	}
	return b, nil
}

// Restore validates all chunks and conflicts before registering any resources.
// All restored machines remain paused until the complete group has loaded.
func (s Service) Restore(ctx context.Context, directory string) error {
	return s.restoreDirectory(ctx, directory, false)
}

func (s Service) restoreDirectory(ctx context.Context, directory string, persistYAML bool) (resultErr error) {
	defer func() {
		if resultErr != nil {
			resultErr = failure("stack bundle restore failed", resultErr)
		}
	}()
	directory, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	b, err := Read(ctx, directory)
	if err != nil {
		return err
	}
	if b.Protection != nil {
		return failure("snapshot requires a password", nil)
	}
	release, err := s.Store.ClaimStackOperation(ctx, b.Stack.Name)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, release()) }()
	if _, err := s.Store.StackRegistration(ctx, b.Stack.Name); !errors.Is(err, identifier.ErrNotFound) {
		return failure("restore requires the original stack to be removed", err)
	}
	if err := s.checkDeviceConflicts(ctx, b); err != nil {
		return err
	}
	names := make([]string, 0, len(b.Machines))
	for name, chunk := range b.Machines {
		for _, target := range []string{chunk.Spec.ID, name} {
			if _, err := s.Store.Resolve(ctx, target); !errors.Is(err, identifier.ErrNotFound) {
				return failure("restore machine identity is already in use", err)
			}
		}
		version, err := s.Runtime.Version(ctx, chunk.Spec.Arch)
		if err != nil {
			return err
		}
		if version != chunk.QEMUVersion {
			return failure("restore requires the captured QEMU version", fmt.Errorf("machine %s: expected %s, found %s", name, chunk.QEMUVersion, version))
		}
		if _, err := os.Lstat(filepath.Join(s.Store.Dir(), "machines", chunk.Spec.ID)); !errors.Is(err, os.ErrNotExist) {
			return failure("restore machine storage already exists", err)
		}
		if chunk.BaseImage != "" {
			if _, err := s.resolveBase(ctx, chunk.BaseImage, chunk.Spec.Arch); err != nil {
				return err
			}
		}
		names = append(names, name)
	}
	for _, network := range b.Networks {
		if !validName(network.ID) || !validName(network.Name) || network.Stack != b.Stack.Name {
			return failure("bundle network identity is invalid", nil)
		}
		for _, target := range []string{network.ID, network.Name} {
			if _, err := s.Store.ResolveNetwork(ctx, target); !errors.Is(err, identifier.ErrNotFound) {
				return failure("restore network identity is already in use", err)
			}
		}
	}
	ids := make([]string, 0, len(b.Machines))
	for _, chunk := range b.Machines {
		ids = append(ids, chunk.Spec.ID)
	}
	if s.WithClaims != nil {
		return s.WithClaims(ctx, ids, func(ctx context.Context) error { return s.restore(ctx, directory, b, names, persistYAML) })
	}
	return s.restore(ctx, directory, b, names, persistYAML)
}

func (s Service) restore(ctx context.Context, directory string, b Bundle, names []string, persistYAML bool) (resultErr error) {
	bindings, err := checkpointPowerBindings(ctx, directory, b)
	if err != nil {
		return err
	}
	unregistered := make(map[string]bool)
	defer func() {
		for directory := range unregistered {
			resultErr = errors.Join(resultErr, os.RemoveAll(directory))
		}
	}()
	for _, chunk := range b.Machines {
		if err := s.Store.ValidateMachineRegistration(ctx, chunk.Spec); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	slices.Sort(names)
	if b.StackYAML != nil {
		b.Stack.Source = filepath.Join(directory, "stack.yaml")
		if persistYAML {
			yamlDir, err := os.MkdirTemp(s.Store.Dir(), "stack-manifest-")
			if err != nil {
				return err
			}
			unregistered[yamlDir] = true
			target := filepath.Join(yamlDir, "stack.yaml")
			if err := copyFile(ctx, b.Stack.Source, target); err != nil {
				return err
			}
			if err := syncDir(yamlDir); err != nil {
				return err
			}
			if err := syncDir(s.Store.Dir()); err != nil {
				return err
			}
			b.Stack.Source = target
		}
	} else {
		// Bundles produced before stack YAML capture retain legacy restore behavior.
		b.Stack.Source = ""
		b.Stack.SourceDigest = ""
	}
	if len(b.Stack.MachineOrder) == 0 {
		b.Stack.MachineOrder = names
	}
	if b.SSHKey != nil {
		if err := s.Store.PutKey(ctx, identity.Key{ID: b.SSHKey.ID, Seed: b.SSHKey.Seed}); err != nil {
			return err
		}
	}
	if err := s.Store.UpsertStackRegistration(ctx, b.Stack); err != nil {
		return err
	}
	if persistYAML && b.StackYAML != nil {
		delete(unregistered, filepath.Dir(b.Stack.Source))
	}
	// Retain partial restores under the stack registration for normal stack down
	// cleanup. Never overwrite another machine or silently cold boot a failure.
	for _, network := range b.Networks {
		network.NamespacePID = 0
		network.NamespaceProcessStartTime = 0
		network.NamespaceHostBootID = ""
		if err := s.Store.AddNetwork(ctx, network); err != nil {
			return err
		}
	}
	if err := s.restoreDevices(ctx, b, root); err != nil {
		return err
	}
	for _, name := range names {
		chunk := b.Machines[name]
		m := chunk.Spec
		for i := range m.Devices {
			m.Devices[i].Library = filepath.Join(s.Store.Dir(), "devices", m.Devices[i].DeviceID, "library.so")
		}
		dir := filepath.Join(s.Store.Dir(), "machines", m.ID)
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
		unregistered[dir] = true
		for key, file := range chunk.Files {
			target := filepath.Join(dir, key)
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err := copyChunk(ctx, root, file, target); err != nil {
				return err
			}
		}
		m.Runtime = nil
		m.BootIntent = nil
		m.State = domain.MachineStopped
		m.DiskPath = filepath.Join(dir, "disk.qcow2")
		m.Image = chunk.Spec.Image
		m.BackingImageID = ""
		// Legacy standalone disks still retain their original immutable provenance.
		if chunk.BaseImage != "" {
			parent, err := s.resolveBase(ctx, chunk.BaseImage, m.Arch)
			if err != nil {
				return err
			}
			if err := s.restoreOverlay(ctx, m.DiskPath, parent); err != nil {
				return err
			}
			m.Image, m.BackingImageID, m.BackingImageHash = chunk.Spec.Image, parent.ID, parent.Hash
		}
		if _, ok := chunk.Files["config-drive.img"]; ok {
			m.ConfigDrivePath = filepath.Join(dir, "config-drive.img")
		} else {
			m.ConfigDrivePath = ""
		}
		if err := s.Store.Add(ctx, m); err != nil {
			return err
		}
		delete(unregistered, dir)
	}
	for _, binding := range bindings {
		if err := s.Store.ConfigurePowerBinding(ctx, binding.BMCMachineID, binding.TargetMachineID, time.Now()); err != nil {
			return err
		}
	}
	// Bind fresh lifecycle authority before any restored device can attach.
	if err := s.Store.SetStackDeviceLifecycle(ctx, b.Stack.Name, true); err != nil {
		return err
	}
	for _, name := range names {
		chunk := b.Machines[name]
		if err := s.RestoreMachine(ctx, chunk.Spec.ID, filepath.Join(s.Store.Dir(), "machines", chunk.Spec.ID, "execution.bin"), chunk.Accelerator); err != nil {
			return err
		}
	}
	for _, name := range names {
		if _, err := s.UnfreezeMachine(ctx, b.Machines[name].Spec.ID); err != nil {
			return err
		}
	}
	return nil
}

// A missing TPM must never be manufactured afresh during checkpoint restore.
func (s Service) validateTPM(m domain.Machine) error {
	if !m.TPM {
		return nil
	}
	for _, name := range []string{"tpm2-00.permall", "vmctl-manufactured.json"} {
		path := filepath.Join(s.Store.Dir(), "machines", m.ID, "tpm", name)
		info, err := os.Lstat(path)
		if err != nil {
			return failure("checkpoint TPM state is missing", fmt.Errorf("machine %s, file %s: %w", m.Name, path, err))
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return failure("checkpoint TPM state is invalid", fmt.Errorf("machine %s, expected nonempty regular file %s", m.Name, path))
		}
	}
	return nil
}
