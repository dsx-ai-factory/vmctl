// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package devicepackage

import (
	"bytes"
	"context"
	"debug/elf"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/buildinput"
	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/clients/qemu/native"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact/devicetest"
	"github.com/nvidia-dev/vmctl/internal/ociregistry"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func buildFixture(t *testing.T, compiler Compiler) *Service {
	t.Helper()
	store, err := state.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return &Service{Store: store, Platform: HostPlatform(), Compiler: compiler}
}

func TestBuildInstallsPackageWithoutRegistryAndTracksContent(t *testing.T) {
	compiler := devicetest.NewCompiler()
	s := buildFixture(t, compiler)
	ref, err := ociregistry.ParseReference("localhost/simple:dev", true)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Build(t.Context(), BuildRequest{Source: t.TempDir(), Reference: ref})
	if err != nil {
		t.Fatal(err)
	}
	m := first.Metadata
	if !deviceartifact.ValidDigest(first.Digest) || first.Reference != ref.Name() || m.Version != DevelopmentVersion || m.Libc.MinimumVersion != deviceartifact.BaselineGlibc ||
		!slices.Equal(m.Runtime.QEMU, []string{native.QEMUVersion}) || !reflect.DeepEqual(m.Device, compiler.Descriptor) || m.Platform != HostPlatform() {
		t.Fatalf("entry=%+v", first)
	}
	if data, err := os.ReadFile(first.LibraryPath); err != nil || deviceartifact.Digest(data) != m.Library.Digest {
		t.Fatalf("library %s: %v", first.LibraryPath, err)
	}
	resolved, err := s.Resolve(t.Context(), ref.Name())
	if err != nil || resolved.Digest != first.Digest {
		t.Fatalf("resolved=%+v err=%v", resolved, err)
	}
	again, err := s.Build(t.Context(), BuildRequest{Source: t.TempDir()})
	if err != nil || again.Digest != first.Digest || again.Reference != "" {
		t.Fatalf("identical rebuild=%+v err=%v, want digest %s", again, err, first.Digest)
	}
	compiler.Revision = 1
	changed, err := s.Build(t.Context(), BuildRequest{Source: t.TempDir(), Reference: ref, Version: "1.2.3"})
	if err != nil || changed.Digest == first.Digest || changed.Metadata.Version != "1.2.3" {
		t.Fatalf("changed rebuild=%+v err=%v", changed, err)
	}
	if resolved, err := s.Resolve(t.Context(), ref.Name()); err != nil || resolved.Digest != changed.Digest {
		t.Fatalf("tag did not move: %+v %v", resolved, err)
	}
	if previous, err := s.Resolve(t.Context(), first.Digest); err != nil || previous.Digest != first.Digest {
		t.Fatalf("previous build must remain addressable by digest: %+v %v", previous, err)
	}
}

func TestBuildReusesPackageForUnchangedInputs(t *testing.T) {
	compiler := devicetest.NewCompiler()
	s := buildFixture(t, compiler)
	source := t.TempDir()
	first, err := s.Build(t.Context(), BuildRequest{Source: source})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := ociregistry.ParseReference("localhost/simple:dev", true)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := s.Build(t.Context(), BuildRequest{Source: source, Reference: ref})
	if err != nil || cached.Digest != first.Digest || cached.Reference != ref.Name() || compiler.Builds != 1 {
		t.Fatalf("cached=%+v err=%v builds=%d", cached, err, compiler.Builds)
	}
	if resolved, err := s.Resolve(t.Context(), ref.Name()); err != nil || resolved.Digest != first.Digest {
		t.Fatalf("cache hit did not tag the package: %+v %v", resolved, err)
	}
	if _, err := s.Build(t.Context(), BuildRequest{Source: source, Version: "1.0.0"}); err != nil || compiler.Builds != 2 {
		t.Fatalf("a changed version must rebuild: builds=%d err=%v", compiler.Builds, err)
	}
	compiler.Revision = 1
	changed, err := s.Build(t.Context(), BuildRequest{Source: source})
	if err != nil || changed.Digest == first.Digest || compiler.Builds != 3 {
		t.Fatalf("changed=%+v err=%v builds=%d", changed, err, compiler.Builds)
	}
	compiler.Revision = 0
	if again, err := s.Build(t.Context(), BuildRequest{Source: source}); err != nil || again.Digest != first.Digest || compiler.Builds != 3 {
		t.Fatalf("restored inputs must reuse the earlier package: %+v err=%v builds=%d", again, err, compiler.Builds)
	}
	if err := os.RemoveAll(filepath.Dir(first.LibraryPath)); err != nil {
		t.Fatal(err)
	}
	if rebuilt, err := s.Build(t.Context(), BuildRequest{Source: source}); err != nil || rebuilt.Digest != first.Digest || compiler.Builds != 4 {
		t.Fatalf("a missing cached package must be rebuilt: %+v err=%v builds=%d", rebuilt, err, compiler.Builds)
	}
}

func TestBuildDoesNotCacheInputsChangedDuringCompile(t *testing.T) {
	compiler := devicetest.NewCompiler()
	compiler.DuringBuild = func() { compiler.Revision = 1 }
	s := buildFixture(t, compiler)
	source := t.TempDir()
	if _, err := s.Build(t.Context(), BuildRequest{Source: source}); err != nil {
		t.Fatal(err)
	}
	compiler.DuringBuild = nil
	compiler.Revision = 0
	if _, err := s.Build(t.Context(), BuildRequest{Source: source}); err != nil || compiler.Builds != 2 {
		t.Fatalf("inputs that changed while compiling were cached: builds=%d err=%v", compiler.Builds, err)
	}
	if _, err := s.Build(t.Context(), BuildRequest{Source: source}); err != nil || compiler.Builds != 2 {
		t.Fatalf("stable inputs were not cached: builds=%d err=%v", compiler.Builds, err)
	}
}

func TestInputHashCoversLocalFilesAndModuleVersions(t *testing.T) {
	module := t.TempDir()
	for name, data := range map[string]string{"go.mod": "module example.com/device\n", "go.sum": "", "main.go": "package main\n", "model/model.go": "package model\n", "README.md": "unused\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(module, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(module, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	local := &godevice.Module{Path: "example.com/device", Dir: module, GoMod: filepath.Join(module, "go.mod")}
	dependency := &godevice.Module{Path: "example.com/dependency", Version: "v1.0.0", Sum: "h1:one", Dir: "/nonexistent/module/cache"}
	inputs := godevice.Inputs{Environment: map[string]string{"GOVERSION": "go1.26.7"}, Packages: []godevice.Package{
		{ImportPath: "fmt", Standard: true, Dir: "/nonexistent/goroot/fmt", GoFiles: []string{"print.go"}},
		{ImportPath: "example.com/device", Dir: module, Module: local, GoFiles: []string{"main.go"}},
		{ImportPath: "example.com/device/model", Dir: filepath.Join(module, "model"), Module: local, GoFiles: []string{"model.go"}},
		{ImportPath: "example.com/dependency", Dir: "/nonexistent/module/cache", Module: dependency, GoFiles: []string{"dependency.go"}},
	}}
	hash := func() string {
		t.Helper()
		metadata, err := buildinput.Calculate(t.Context(), inputRequest(inputs, map[string]string{}))
		if err != nil {
			t.Fatal(err)
		}
		return metadata.Hash
	}
	original := hash()
	if err := os.WriteFile(filepath.Join(module, "README.md"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if hash() != original {
		t.Fatal("a file outside the build changed the hash")
	}
	for _, change := range []struct {
		name  string
		apply func()
	}{
		{"imported package source", func() {
			if err := os.WriteFile(filepath.Join(module, "model", "model.go"), []byte("package model // changed\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"go.sum", func() {
			if err := os.WriteFile(filepath.Join(module, "go.sum"), []byte("example.com/dependency v1.0.0 h1:one\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"module version", func() { dependency.Version, dependency.Sum = "v1.0.1", "h1:two" }},
		{"toolchain", func() { inputs.Environment["GOVERSION"] = "go1.26.8" }},
	} {
		before := hash()
		change.apply()
		if hash() == before {
			t.Errorf("%s did not change the hash", change.name)
		}
	}
}

func TestBuildRejectsGeneratedInterfaceBeforeCompiling(t *testing.T) {
	compiler := devicetest.NewCompiler("only")
	s := buildFixture(t, compiler)
	source := t.TempDir()
	_, err := s.Build(t.Context(), BuildRequest{Source: source})
	want := "native device declares an invalid interface\n  source directory: " + source + "\n  hint: fix the device's setup declarations"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v\nwant %s", err, want)
	}
	if compiler.Builds != 0 {
		t.Fatalf("compiled %d times after an invalid interface", compiler.Builds)
	}
	if entries, err := s.List(t.Context()); err != nil || len(entries) != 0 {
		t.Fatalf("entries=%+v err=%v", entries, err)
	}
}

func TestBuildRejectsMissingSource(t *testing.T) {
	s := buildFixture(t, devicetest.NewCompiler())
	source := filepath.Join(t.TempDir(), "missing")
	_, err := s.Build(t.Context(), BuildRequest{Source: source})
	want := "device build source is not a directory\n  expected path: " + source + "\n  hint: select the device's Go main package directory"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v\nwant %s", err, want)
	}
}

// A real toolchain build must be reproducible: stacks rely on an unchanged
// source producing the same digest so that its guests are not restarted.
func TestBuildRealDeviceIsReproducibleAndDescribedBySetup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native devices require Linux")
	}
	source, err := filepath.Abs(filepath.Join("testdata", "device"))
	if err != nil {
		t.Fatal(err)
	}
	compiler := &countingCompiler{}
	s := buildFixture(t, compiler)
	first, err := s.Build(t.Context(), BuildRequest{Source: source})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Build(t.Context(), BuildRequest{Source: source})
	if err != nil || second.Digest != first.Digest || compiler.builds != 1 {
		t.Fatalf("unchanged source was not reused: %+v err=%v builds=%d", second, err, compiler.builds)
	}
	// Bypass the input cache to check that the compiled output is reproducible.
	uncached := buildFixture(t, compiler)
	third, err := uncached.Build(t.Context(), BuildRequest{Source: source})
	if err != nil || compiler.builds != 2 {
		t.Fatalf("fresh cache did not compile: err=%v builds=%d", err, compiler.builds)
	}
	if first.Digest != third.Digest {
		t.Fatalf("rebuild changed digest: %s != %s", first.Digest, third.Digest)
	}
	inputs, err := godevice.ListInputs(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(inputs.Packages, func(p godevice.Package) bool {
		return p.ImportPath == "github.com/nvidia-dev/vmctl/pkg/device/native" && len(p.CgoFiles) != 0
	}) {
		t.Fatal("device inputs omit the imported native SDK package")
	}
	d := first.Metadata.Device
	left, right := d.Ports["left"], d.Ports["right"]
	if d.Name != "fixture" || len(d.Ports) != 2 || left.PCI != (device.PCIIdentity{VendorID: 0x1234, DeviceID: 0x11f0, ClassID: 0x0880}) || left.NoINTx || !right.NoINTx || !slices.Equal(left.BARs, []uint64{4096}) {
		t.Fatalf("descriptor=%+v", d)
	}
	library, err := os.ReadFile(first.LibraryPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := newestGlibcImport(t, library); first.Metadata.Libc.MinimumVersion != want {
		t.Fatalf("minimum glibc=%q want %q", first.Metadata.Libc.MinimumVersion, want)
	}
}

// newestGlibcImport independently reads the versioned glibc symbol imports.
func newestGlibcImport(t *testing.T, library []byte) string {
	t.Helper()
	f, err := elf.NewFile(bytes.NewReader(library))
	if err != nil {
		t.Fatal(err)
	}
	symbols, err := f.ImportedSymbols()
	if err != nil {
		t.Fatal(err)
	}
	newest := []int{2, 17}
	for _, symbol := range symbols {
		version, ok := strings.CutPrefix(symbol.Version, "GLIBC_")
		if !ok {
			continue
		}
		var parts []int
		for _, part := range strings.Split(version, ".") {
			n, err := strconv.Atoi(part)
			if err != nil {
				t.Fatalf("symbol %s version %q: %v", symbol.Name, symbol.Version, err)
			}
			parts = append(parts, n)
		}
		if slices.Compare(parts, newest) > 0 {
			newest = parts
		}
	}
	text := make([]string, len(newest))
	for i, n := range newest {
		text[i] = strconv.Itoa(n)
	}
	return strings.Join(text, ".")
}

// countingCompiler uses the real toolchain and counts compilations.
type countingCompiler struct {
	godevice.Compiler
	builds int
}

func (c *countingCompiler) Build(ctx context.Context, source, output string) error {
	c.builds++
	return c.Compiler.Build(ctx, source, output)
}
