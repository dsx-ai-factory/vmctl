// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stackregistry

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/guestenv"
	"github.com/NVIDIA/vmctl/internal/identity"
	"github.com/NVIDIA/vmctl/internal/stackbundle"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func fixture(t *testing.T, payload string) string {
	t.Helper()
	dir := t.TempDir()
	b := stackbundle.Bundle{Version: stackbundle.Version, Stack: domain.StackRegistration{Name: "kube"}, Machines: map[string]stackbundle.Machine{}}
	yaml := []byte("version: '0.6'\nname: kube\nvms: {}\n")
	if err := os.WriteFile(filepath.Join(dir, "stack.yaml"), yaml, 0600); err != nil {
		t.Fatal(err)
	}
	b.StackYAML = &stackbundle.File{Path: "stack.yaml", Size: int64(len(yaml)), SHA256: digest(yaml).Hex}
	b.Stack.SourceDigest = "sha256:" + b.StackYAML.SHA256
	for _, node := range []string{"control", "worker-a", "worker-b"} {
		m := stackbundle.Machine{Spec: domain.Machine{ID: node, Name: node, Stack: "kube", DiskPath: "/original/disk", TPM: true}, QEMUVersion: "test", Files: map[string]stackbundle.File{}}
		for _, key := range []string{"disk.qcow2", "execution.bin", "tpm/tpm2-00.permall", "tpm/vmctl-manufactured.json"} {
			path := filepath.Join("kube", node, key)
			data := []byte(payload + key)
			if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(path)), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, path), data, 0600); err != nil {
				t.Fatal(err)
			}
			m.Files[key] = stackbundle.File{Path: path, Size: int64(len(data)), SHA256: digest(data).Hex}
		}
		b.Machines[node] = m
	}
	devicePath := "kube/.devices/mlx5/library.so"
	library := []byte("checkpointable-device-library")
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(devicePath)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, devicePath), library, 0600); err != nil {
		t.Fatal(err)
	}
	b.Devices = map[string]stackbundle.Device{"mlx5": {
		Spec:        domain.VirtualDevice{ID: "nic", Name: "kube/mlx5", Stack: "kube"},
		Directories: []string{"files/empty"},
		Files:       map[string]stackbundle.File{"library.so": {Path: devicePath, Size: int64(len(library)), SHA256: digest(library).Hex}},
	}}
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bundle.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func localRegistry(t *testing.T) name.Reference {
	t.Helper()
	s := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(s.Close)
	ref, err := name.ParseReference(strings.TrimPrefix(s.URL, "http://")+"/stacks/kube:test", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func TestRoundTripAndTagProtection(t *testing.T) {
	ref := localRegistry(t)
	c := Client{}
	source := fixture(t, "original-")
	h, err := c.Push(t.Context(), ref, source, false)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := c.Push(t.Context(), ref, source, false); err != nil || again != h {
		t.Fatalf("idempotent push: %s %v", again, err)
	}
	output := filepath.Join(t.TempDir(), "restored")
	got, err := c.Pull(t.Context(), ref.Context().Digest(h), output)
	if err != nil || got != h {
		t.Fatalf("pull %s: %v", got, err)
	}
	b, err := stackbundle.Read(t.Context(), output)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Machines) != 3 {
		t.Fatalf("lost machines: %d", len(b.Machines))
	}
	if len(b.Devices) != 1 || b.Devices["mlx5"].Directories[0] != "files/empty" {
		t.Fatal("lost device metadata")
	}
	for _, path := range []string{"bundle.json", "stack.yaml", "kube/.devices/mlx5/library.so"} {
		want, err := os.ReadFile(filepath.Join(source, path))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(output, path))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(want, got) {
			t.Fatalf("changed %s", path)
		}
	}
	if info, err := os.Stat(output); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("directory permissions: %v %v", info, err)
	}
	for _, m := range b.Machines {
		for _, f := range m.Files {
			want, err := os.ReadFile(filepath.Join(source, f.Path))
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(output, f.Path))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(want, got) {
				t.Fatalf("changed chunk %s", f.Path)
			}
			info, err := os.Stat(filepath.Join(output, f.Path))
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("file permissions: %v %v", info, err)
			}
		}
	}
	if _, err := c.Pull(t.Context(), ref, output); err == nil {
		t.Fatal("overwrote existing bundle")
	}
	changed := fixture(t, "changed-")
	_, err = c.Push(t.Context(), ref, changed, false)
	var d *diagnostic.Error
	if !errors.As(err, &d) || d.Code != diagnostic.CodeConflict {
		t.Fatalf("tag conflict: %v", err)
	}
	wantConflict := "stack bundle tag already refers to different content\n  reference: " + ref.Name() + "\n  hint: choose another tag or use --replace"
	if err.Error() != wantConflict {
		t.Fatalf("conflict diagnostic: %q", err.Error())
	}
	if next, err := c.Push(t.Context(), ref, changed, true); err != nil || next == h {
		t.Fatalf("replace: %s %v", next, err)
	}
}

func TestRegistryFailurePreservesCauseAndContext(t *testing.T) {
	ref, err := name.ParseReference("nvcr.io/example/stack:test")
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("chunk changed during upload preparation: kube/control/execution.bin")
	got := failure("push", ref, cause)
	want := "stack bundle push failed\n  reference: nvcr.io/example/stack:test\n  system error: chunk changed during upload preparation: kube/control/execution.bin"
	if got.Error() != want || !errors.Is(got, cause) {
		t.Fatalf("diagnostic: %v", got)
	}
}

func TestRejectsCorruptSourceAndCancelledPush(t *testing.T) {
	ref := localRegistry(t)
	source := fixture(t, "payload")
	if err := os.WriteFile(filepath.Join(source, "kube/control/execution.bin"), []byte("corrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Client{}).Push(t.Context(), ref, source, false); err == nil {
		t.Fatal("published corrupt source")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (Client{}).Push(ctx, ref, fixture(t, "valid"), false); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestPullRejectsUntrustedMetadataAndCleansStaging(t *testing.T) {
	for _, kind := range []string{"traversal", "checksum", "size", "version", "config-bound"} {
		t.Run(kind, func(t *testing.T) {
			ref := localRegistry(t)
			c := Client{}
			if _, err := c.Push(t.Context(), ref, fixture(t, "payload"), false); err != nil {
				t.Fatal(err)
			}
			img, err := remote.Image(ref)
			if err != nil {
				t.Fatal(err)
			}
			config, err := img.RawConfigFile()
			if err != nil {
				t.Fatal(err)
			}
			var b stackbundle.Bundle
			if err := json.Unmarshal(config, &b); err != nil {
				t.Fatal(err)
			}
			m := b.Machines["control"]
			f := m.Files["disk.qcow2"]
			switch kind {
			case "traversal":
				f.Path = "../escape"
			case "checksum":
				f.SHA256 = strings.Repeat("0", 64)
			case "size":
				f.Size--
			case "version":
				b.Version = -1
			case "config-bound":
				m.Spec.Env = map[string]string{"OVERSIZED": strings.Repeat("x", maxConfig+1)}
			}
			m.Files["disk.qcow2"] = f
			b.Machines["control"] = m
			config, err = json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			if err := remote.Write(ref, checkpointImage{Image: img, config: config}); err != nil {
				t.Fatal(err)
			}
			parent := t.TempDir()
			if _, err := c.Pull(t.Context(), ref, filepath.Join(parent, "bundle")); err == nil {
				t.Fatal("accepted invalid artifact")
			}
			entries, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("left partial output: %v", entries)
			}
		})
	}
}

func TestProtectedRegistryRoundTrip(t *testing.T) {
	source := fixture(t, "secret-memory-")
	key, err := identity.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := stackbundle.Read(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	bundle.Stack.SSHKeyID = key.ID
	bundle.SSHKey = &stackbundle.SnapshotKey{ID: key.ID, Seed: key.Seed}
	for name, machine := range bundle.Machines {
		machine.Spec.Env = map[string]string{guestenv.SSHAuthorizedKeyEnvironment: strings.TrimSpace(public)}
		bundle.Machines[name] = machine
	}
	metadata, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "bundle.json"), metadata, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Client{}).Push(t.Context(), localRegistry(t), source, false); err == nil {
		t.Fatal("published plaintext SSH private key")
	}

	protected := filepath.Join(t.TempDir(), "protected")
	if err := stackbundle.Protect(t.Context(), source, protected, "test password"); err != nil {
		t.Fatal(err)
	}
	ref := localRegistry(t)
	c := Client{}
	hash, err := c.Push(t.Context(), ref, protected, false)
	if err != nil {
		t.Fatal(err)
	}
	img, err := remote.Image(ref)
	if err != nil {
		t.Fatal(err)
	}
	m, err := img.Manifest()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Layers) != 1 || m.Layers[0].MediaType != protectedLayerType {
		t.Fatal("ciphertext was recompressed or split")
	}
	pulled := filepath.Join(t.TempDir(), "pulled")
	if _, err := c.Pull(t.Context(), ref.Context().Digest(hash), pulled); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "plain")
	if err := stackbundle.Unprotect(t.Context(), pulled, restored, "test password"); err != nil {
		t.Fatal(err)
	}
	b, err := stackbundle.Read(t.Context(), restored)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Machines) != 3 || len(b.Devices) != 1 {
		t.Fatal("lost snapshot assets")
	}
	if b.SSHKey == nil || b.SSHKey.ID != key.ID || !bytes.Equal(b.SSHKey.Seed, key.Seed) {
		t.Fatal("lost encrypted stack SSH identity")
	}
}

func TestPullLegacyGzipStack(t *testing.T) {
	source := fixture(t, "legacy-")
	b, err := stackbundle.Read(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	files, err := chunks(b)
	if err != nil {
		t.Fatal(err)
	}
	var layers []v1.Layer
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(source, file.Path))
		if err != nil {
			t.Fatal(err)
		}
		var payload bytes.Buffer
		writer := gzip.NewWriter(&payload)
		if _, err := writer.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		layers = append(layers, static.NewLayer(payload.Bytes(), legacyLayerType))
	}
	base, err := mutate.AppendLayers(empty.Image, layers...)
	if err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	legacy := checkpointImage{Image: mutate.MediaType(base, types.OCIManifestSchema1), config: config}
	c := Client{}
	ref := localRegistry(t)
	if err := remote.Write(ref, legacy, c.options(t.Context())...); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "legacy")
	if _, err := c.Pull(t.Context(), ref, output); err != nil {
		t.Fatal(err)
	}
	if _, err := stackbundle.Read(t.Context(), output); err != nil {
		t.Fatal(err)
	}
}

func TestGroupSSHKeysRequireProtection(t *testing.T) {
	for _, key := range []stackbundle.StackMember{
		{Registration: domain.StackRegistration{Name: "fabric", SSHKeyID: "key"}},
		{Registration: domain.StackRegistration{Name: "fabric"}, Key: &stackbundle.SnapshotKey{ID: "key", Seed: []byte("private")}},
	} {
		_, err := chunks(stackbundle.Bundle{Group: []stackbundle.StackMember{key}})
		if err == nil || err.Error() != "stack SSH keys require a protected snapshot" {
			t.Fatalf("group key protection error: %v", err)
		}
	}
}

func TestChunksIncludeReadOnlyBMCMedia(t *testing.T) {
	b := stackbundle.Bundle{Media: map[string]stackbundle.Media{"media-id": {File: stackbundle.File{Path: "cluster/.media/media-id/disk.raw", SHA256: strings.Repeat("a", 64), Size: 4096}}}}
	files, err := chunks(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != b.Media["media-id"].File {
		t.Fatal("OCI transport omitted BMC media")
	}
}

func TestRoundTripConfigLargerThanOneMiB(t *testing.T) {
	source := fixture(t, "large-config-")
	b, err := stackbundle.Read(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	// Large stacks accumulate hardware and device descriptors. A metadata value
	// reproduces their config size without allocating large guest disk fixtures.
	m := b.Machines["control"]
	m.Spec.Env = map[string]string{"CHECKPOINT_METADATA": strings.Repeat("x", (1<<20)+1024)}
	b.Machines["control"] = m
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) <= 1<<20 {
		t.Fatal("fixture does not cross old config limit")
	}
	if err := os.WriteFile(filepath.Join(source, "bundle.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	c := Client{}
	ref := localRegistry(t)
	h, err := c.Push(t.Context(), ref, source, false)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "restored")
	if got, err := c.Pull(t.Context(), ref.Context().Digest(h), output); err != nil || got != h {
		t.Fatalf("large-config pull: %s %v", got, err)
	}
	restored, err := stackbundle.Read(t.Context(), output)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Machines["control"].Spec.Env["CHECKPOINT_METADATA"] != m.Spec.Env["CHECKPOINT_METADATA"] {
		t.Fatal("large config lost state")
	}
}
