package imageartifact

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	hash, err := Hash(image)
	if err != nil {
		t.Fatal(err)
	}
	image.Hash = hash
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
	hash, err := Hash(image)
	if err != nil {
		t.Fatal(err)
	}
	image.Hash = hash
	var archive bytes.Buffer
	if err := Write(&archive, image); err != nil {
		t.Fatal(err)
	}
	data := archive.Bytes()
	_, _, err = Read(bytes.NewReader(data[:len(data)/2]), filepath.Join(t.TempDir(), "out.raw"))
	if err == nil {
		t.Fatal("truncated artifact succeeded")
	}
}

func TestReadDiscardsRetiredProfileProvenance(t *testing.T) {
	payload := []byte("verified disk")
	manifest := testManifest(t, payload)
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	fields["profile"] = map[string]any{
		"suite": "legacy", "name": "node", "protocol": 1,
		"definitionDigest": "sha256:" + strings.Repeat("a", 64),
		"buildDigest":      "sha256:" + strings.Repeat("b", 64),
	}
	encoded, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	archive := testArchive(t, encoded, manifest.Disk.Name, payload, "")
	if _, _, err := Read(bytes.NewReader(archive), filepath.Join(t.TempDir(), "disk.raw")); err != nil {
		t.Fatalf("Read legacy artifact: %v", err)
	}
}

func TestReadRejectsTrailingData(t *testing.T) {
	payload := []byte("disk")
	path := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	image := domain.Image{Tag: "base", Version: 1, DiskPath: path, Format: "raw", Arch: "x86_64", SizeBytes: int64(len(payload)), ContentDigest: digest(payload), IdentityVersion: IdentityVersion, CreatedAt: time.Now().UTC()}
	hash, err := Hash(image)
	if err != nil {
		t.Fatal(err)
	}
	image.Hash = hash
	var archive bytes.Buffer
	if err := Write(&archive, image); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.WriteString("unexpected"); err != nil {
		t.Fatal(err)
	}
	_, _, err = Read(bytes.NewReader(archive.Bytes()), filepath.Join(t.TempDir(), "out.raw"))
	if err == nil || !strings.Contains(err.Error(), "trailing data") {
		t.Fatalf("Read error = %v, want trailing data", err)
	}
}

func TestReadRejectsUntrustedManifestAndArchiveContent(t *testing.T) {
	payload := []byte("verified disk")
	manifest := testManifest(t, payload)
	tests := []struct {
		name      string
		mutate    func(map[string]any)
		extraName string
		want      string
	}{
		{name: "unknown field", mutate: func(fields map[string]any) { fields["unknown"] = true }, want: "unknown field"},
		{name: "unsupported schema", mutate: func(fields map[string]any) { fields["schema"] = "vm.image/v99" }, want: "unsupported image artifact schema"},
		{name: "identity mismatch", mutate: func(fields map[string]any) { fields["hash"] = "sha256:" + strings.Repeat("0", 64) }, want: "identity hash"},
		{name: "disk digest mismatch", mutate: func(fields map[string]any) {
			disk := fields["disk"].(map[string]any)
			disk["contentDigest"] = "sha256:" + strings.Repeat("0", 64)
		}, want: "disk digest"},
		{name: "unexpected entry", extraName: "extra", want: "unexpected entry"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatal(err)
			}
			if test.mutate != nil {
				test.mutate(fields)
			}
			encoded, err = json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			archive := testArchive(t, encoded, manifest.Disk.Name, payload, test.extraName)
			_, _, err = Read(bytes.NewReader(archive), filepath.Join(t.TempDir(), "disk.raw"))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Read error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestReadCreatesOwnerOnlyDisk(t *testing.T) {
	payload := []byte("disk")
	manifest := testManifest(t, payload)
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "disk.raw")
	if _, _, err := Read(bytes.NewReader(testArchive(t, encoded, manifest.Disk.Name, payload, "")), destination); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("imported disk mode = %o, want 600", info.Mode().Perm())
	}
}

func testManifest(t *testing.T, payload []byte) Manifest {
	t.Helper()
	image := domain.Image{Format: "raw", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, ContentDigest: digest(payload)}
	hash, err := Hash(image)
	if err != nil {
		t.Fatal(err)
	}
	return Manifest{
		Schema: Schema, IdentityVersion: IdentityVersion, Hash: hash,
		Source:   Source{Name: "base", Version: 1, CreatedAt: time.Now().UTC()},
		Disk:     Disk{Name: "disk.raw", Format: "raw", SizeBytes: int64(len(payload)), ContentDigest: image.ContentDigest},
		Hardware: Hardware{Arch: image.Arch, CPUs: image.CPUs, MemoryMiB: image.MemoryMiB},
	}
}

func testArchive(t *testing.T, manifest []byte, diskName string, payload []byte, extraName string) []byte {
	t.Helper()
	var result bytes.Buffer
	gz := gzip.NewWriter(&result)
	tw := tar.NewWriter(gz)
	entries := []struct {
		name string
		data []byte
	}{{manifestName, manifest}, {diskName, payload}}
	if extraName != "" {
		entries = append(entries, struct {
			name string
			data []byte
		}{extraName, []byte("extra")})
	}
	for _, entry := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: entry.name, Mode: 0o600, Size: int64(len(entry.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return result.Bytes()
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
