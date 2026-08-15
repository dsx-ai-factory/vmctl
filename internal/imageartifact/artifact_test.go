package imageartifact

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
)

func TestHashExcludesLocalVersionIdentity(t *testing.T) {
	base := domain.Image{
		ID: "first", Tag: "ubuntu", Version: 1, DiskPath: "/one", CreatedAt: time.Unix(1, 0),
		Format: "qcow2", Arch: "x86_64", CPUs: 2, MemoryMiB: 2048,
		ContentDigest: "sha256:" + strings.Repeat("a", 64),
	}
	other := base
	other.ID, other.Tag, other.Version, other.DiskPath, other.CreatedAt = "second", "renamed", 42, "/two", time.Unix(99, 0)
	firstHash, err := Hash(base)
	if err != nil {
		t.Fatal(err)
	}
	secondHash, err := Hash(other)
	if err != nil {
		t.Fatal(err)
	}
	if firstHash != secondHash {
		t.Fatalf("local identity changed hash: %q != %q", firstHash, secondHash)
	}
	other.MemoryMiB++
	changedHash, err := Hash(other)
	if err != nil {
		t.Fatal(err)
	}
	if changedHash == firstHash {
		t.Fatal("functional metadata did not change hash")
	}
}

func TestWriteReadRoundTrip(t *testing.T) {
	sourcePath := filepath.Join(t.TempDir(), "disk.qcow2")
	payload := bytes.Repeat([]byte("disk payload\x00"), 1024)
	if err := os.WriteFile(sourcePath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	image := domain.Image{
		Tag: "demo/base", Version: 3, DiskPath: sourcePath, Format: "qcow2",
		Arch: "x86_64", CPUs: 4, MemoryMiB: 4096, SSHUser: "ubuntu",
		SizeBytes: int64(len(payload)), ContentDigest: digest(payload), Managed: true,
		IdentityVersion: IdentityVersion, CreatedAt: time.Now().UTC().Truncate(time.Second),
	}
	image.Hash, _ = Hash(image)
	var archive bytes.Buffer
	if err := Write(&archive, image); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "imported.qcow2")
	got, source, err := Read(bytes.NewReader(archive.Bytes()), destination)
	if err != nil {
		t.Fatal(err)
	}
	if got.Hash != image.Hash || got.ContentDigest != image.ContentDigest || got.Format != image.Format {
		t.Fatalf("imported image = %#v", got)
	}
	if source.Name != image.Tag || source.Version != image.Version || !source.CreatedAt.Equal(image.CreatedAt) {
		t.Fatalf("source provenance = %#v", source)
	}
	data, err := os.ReadFile(destination)
	if err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("imported disk mismatch: %v", err)
	}
}

func TestReadRejectsTruncatedArtifact(t *testing.T) {
	payload := []byte("disk")
	path := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	image := domain.Image{Tag: "base", Version: 1, DiskPath: path, Format: "raw", Arch: "x86_64", SizeBytes: int64(len(payload)), ContentDigest: digest(payload), IdentityVersion: IdentityVersion, CreatedAt: time.Now().UTC()}
	image.Hash, _ = Hash(image)
	var archive bytes.Buffer
	if err := Write(&archive, image); err != nil {
		t.Fatal(err)
	}
	data := archive.Bytes()
	_, _, err := Read(bytes.NewReader(data[:len(data)/2]), filepath.Join(t.TempDir(), "out.raw"))
	if err == nil {
		t.Fatal("truncated artifact succeeded")
	}
}

func TestReadRejectsTrailingData(t *testing.T) {
	payload := []byte("disk")
	path := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	image := domain.Image{Tag: "base", Version: 1, DiskPath: path, Format: "raw", Arch: "x86_64", SizeBytes: int64(len(payload)), ContentDigest: digest(payload), IdentityVersion: IdentityVersion, CreatedAt: time.Now().UTC()}
	image.Hash, _ = Hash(image)
	var archive bytes.Buffer
	if err := Write(&archive, image); err != nil {
		t.Fatal(err)
	}
	archive.WriteString("unexpected")
	_, _, err := Read(bytes.NewReader(archive.Bytes()), filepath.Join(t.TempDir(), "out.raw"))
	if err == nil || !strings.Contains(err.Error(), "trailing data") {
		t.Fatalf("Read error = %v, want trailing data", err)
	}
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
