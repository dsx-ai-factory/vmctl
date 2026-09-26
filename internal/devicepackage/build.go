// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package devicepackage

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/nvidia-dev/vmctl/internal/buildinput"
	"github.com/nvidia-dev/vmctl/internal/clients/deviceregistry"
	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/clients/qemu/native"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// DevelopmentVersion identifies packages built without an explicit release version.
const DevelopmentVersion = "0.0.0-dev"

// BuildRequest selects a device's Go main package. Reference optionally
// records a local tag; Version defaults to DevelopmentVersion.
type BuildRequest struct {
	Source    string
	Reference name.Reference
	Version   string
}

// Build compiles a host-platform package and installs it in the local cache.
// Its interface comes from the device's registered setup, never from files in
// the source tree. Builds are keyed by a hash of every input the go command
// reports, as image builds are keyed by their build directory: unchanged
// inputs reuse the cached package without compiling.
func (s *Service) Build(ctx context.Context, request BuildRequest) (_ deviceartifact.Entry, returnErr error) {
	if s == nil || s.Compiler == nil {
		return deviceartifact.Entry{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device compiler is unavailable"}
	}
	info, err := os.Stat(request.Source)
	if err != nil || !info.IsDir() {
		return deviceartifact.Entry{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device build source is not a directory",
			Fields: []diagnostic.Field{{Label: "expected path", Value: request.Source}}, Hint: "select the device's Go main package directory", Cause: err}
	}
	version := request.Version
	if version == "" {
		version = DevelopmentVersion
	}
	key, err := s.inputHash(ctx, request.Source, version)
	if err != nil {
		return deviceartifact.Entry{}, err
	}
	if entry, found, err := s.cachedBuild(ctx, key, request.Reference); err != nil || found {
		return entry, err
	}
	generated, err := s.Compiler.Describe(ctx, request.Source)
	if err != nil {
		return deviceartifact.Entry{}, err
	}
	descriptor, err := deviceartifact.DecodeDescriptor(generated)
	if err != nil {
		return deviceartifact.Entry{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native device declares an invalid interface",
			Fields: []diagnostic.Field{{Label: "source directory", Value: request.Source}}, Hint: "fix the device's setup declarations", Cause: err}
	}
	workspace, err := os.MkdirTemp("", "vm-device-build-")
	if err != nil {
		return deviceartifact.Entry{}, localError("device build workspace cannot be created", os.TempDir(), err)
	}
	defer func() {
		if err := os.RemoveAll(workspace); err != nil {
			returnErr = errors.Join(returnErr, localError("device build workspace cannot be removed", workspace, err))
		}
	}()
	path := filepath.Join(workspace, "device.so")
	if err := s.Compiler.Build(ctx, request.Source, path); err != nil {
		return deviceartifact.Entry{}, err
	}
	library, err := readFile(path, deviceartifact.MaxLibrarySize)
	if err != nil {
		return deviceartifact.Entry{}, err
	}
	libc, err := deviceartifact.MinimumGlibc(library)
	if err != nil {
		return deviceartifact.Entry{}, err
	}
	b, err := deviceregistry.Encode(deviceartifact.Bundle{Library: library, Metadata: deviceartifact.Metadata{
		Schema: deviceartifact.Schema, Name: descriptor.Name, Version: version, Platform: s.Platform,
		Runtime:            deviceartifact.Runtime{NativeABI: 2, Frontend: "vmctl-pci-v2", QEMU: []string{native.QEMUVersion}},
		Libc:               deviceartifact.Libc{Name: "glibc", MinimumVersion: libc},
		GuestArchitectures: []string{"x86_64", "aarch64"}, GuestMachines: []string{"q35", "virt"},
		Device:  descriptor,
		Library: deviceartifact.Library{Digest: deviceartifact.Digest(library), Size: int64(len(library))},
	}})
	if err != nil {
		return deviceartifact.Entry{}, err
	}
	// Only remember the key if no input changed while compiling; otherwise the
	// package may contain newer source than the key describes.
	after, err := s.inputHash(ctx, request.Source, version)
	if err != nil {
		return deviceartifact.Entry{}, err
	}
	release, err := s.lock(ctx)
	if err != nil {
		return deviceartifact.Entry{}, err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	if err := s.install(ctx, b); err != nil {
		return deviceartifact.Entry{}, err
	}
	if after == key {
		builds, err := s.index(buildsFile, buildsSubject)
		if err != nil {
			return deviceartifact.Entry{}, err
		}
		builds[key] = b.Digest
		if err := s.saveIndex(buildsFile, buildsSubject, builds); err != nil {
			return deviceartifact.Entry{}, err
		}
	}
	return s.entry(b.Digest, b.Metadata, request.Reference)
}

const (
	buildsFile    = "builds.json"
	buildsSubject = "device build cache entries"
	// builderVersion changes whenever vmctl derives package metadata differently.
	builderVersion = "vm.device/build/v1"
)

// cachedBuild returns the package previously built from identical inputs.
func (s *Service) cachedBuild(ctx context.Context, key string, ref name.Reference) (_ deviceartifact.Entry, _ bool, returnErr error) {
	release, err := s.lock(ctx)
	if err != nil {
		return deviceartifact.Entry{}, false, err
	}
	defer func() { returnErr = errors.Join(returnErr, release()) }()
	builds, err := s.index(buildsFile, buildsSubject)
	if err != nil {
		return deviceartifact.Entry{}, false, err
	}
	digest, found := builds[key]
	if !found {
		return deviceartifact.Entry{}, false, nil
	}
	b, err := s.load(digest)
	if errors.Is(err, os.ErrNotExist) {
		return deviceartifact.Entry{}, false, nil
	}
	if err != nil {
		return deviceartifact.Entry{}, false, err
	}
	entry, err := s.entry(digest, b.Metadata, ref)
	return entry, err == nil, err
}

// entry describes an installed package and optionally tags it. The caller
// holds the cache claim.
func (s *Service) entry(digest string, metadata deviceartifact.Metadata, ref name.Reference) (deviceartifact.Entry, error) {
	entry := deviceartifact.Entry{Digest: digest, Metadata: metadata, LibraryPath: filepath.Join(s.directory(digest), "device.so")}
	if ref == nil {
		return entry, nil
	}
	refs, err := s.references()
	if err != nil {
		return deviceartifact.Entry{}, err
	}
	refs[ref.Name()] = digest
	if err := s.saveReferences(refs); err != nil {
		return deviceartifact.Entry{}, err
	}
	entry.Reference = ref.Name()
	return entry, nil
}

func (s *Service) inputHash(ctx context.Context, source, version string) (string, error) {
	inputs, err := s.Compiler.Inputs(ctx, source)
	if err != nil {
		return "", err
	}
	metadata, err := buildinput.Calculate(ctx, inputRequest(inputs, map[string]string{
		"device:builder": builderVersion, "device:version": version, "device:qemu": native.QEMUVersion,
		"device:platform": s.Platform.OS + "/" + s.Platform.Architecture + "/" + s.Platform.Variant,
	}))
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native device build inputs cannot be hashed",
			Fields: []diagnostic.Field{{Label: "source directory", Value: source}}, Hint: "replace symbolic links or special files among the device's Go sources", Cause: err}
	}
	return metadata.Hash, nil
}

// inputRequest hashes the files of locally editable modules. Module-cache
// content is immutable, so its version and go.sum hash identify it.
func inputRequest(inputs godevice.Inputs, arguments map[string]string) buildinput.Request {
	request := buildinput.Request{Arguments: arguments}
	for name, value := range inputs.Environment {
		request.Arguments["go:"+name] = value
	}
	modules := make(map[string]bool)
	for _, p := range inputs.Packages {
		if p.Standard {
			continue
		}
		kind, root := "package:"+p.ImportPath, p.Dir
		if p.Module != nil {
			m := p.Module
			if m.Replace != nil {
				m = m.Replace
			}
			if m.Version != "" && m.Sum != "" {
				request.Arguments["module:"+p.Module.Path] = m.Version + " " + m.Sum
				continue
			}
			kind, root = "module:"+p.Module.Path, m.Dir
			if !modules[p.Module.Path] {
				modules[p.Module.Path] = true
				for _, file := range []string{m.GoMod, filepath.Join(m.Dir, "go.sum")} {
					// An absent go.sum is normal; hashing reports any other problem.
					if _, err := os.Lstat(file); file == "" || errors.Is(err, fs.ErrNotExist) {
						continue
					}
					request.Sources = append(request.Sources, buildinput.Source{Kind: kind, Root: root, Path: file})
				}
			}
		}
		for _, file := range p.Files() {
			request.Sources = append(request.Sources, buildinput.Source{Kind: kind, Root: root, Path: filepath.Join(p.Dir, file)})
		}
	}
	return request
}
