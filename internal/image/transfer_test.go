package image

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

func TestImageServiceExportsAndImportsFile(t *testing.T) {
	sourceStore := state.MustNew(t.TempDir())
	sourceDisk := filepath.Join(t.TempDir(), "disk.qcow2")
	if err := os.WriteFile(sourceDisk, []byte("portable image"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceImage, err := sourceStore.PublishImage(t.Context(), domain.Image{
		ID: "source-version", Tag: "demo/base", DiskPath: sourceDisk, Format: "qcow2",
		Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, CreatedAt: time.Now().UTC().Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	artifactPath := filepath.Join(t.TempDir(), "base.vmi")
	exporter := NewImageService(sourceStore, nil, nil)
	result, err := exporter.Export(t.Context(), ExportRequest{Target: sourceImage.Tag, Destination: artifactPath})
	if err != nil {
		t.Fatal(err)
	}
	if result.Streamed || result.Image.Hash != sourceImage.Hash {
		t.Fatalf("export result = %#v", result)
	}
	info, err := os.Stat(artifactPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("artifact mode = %v, want 0600", info.Mode().Perm())
	}

	destinationStore := state.MustNew(t.TempDir())
	importer := NewImageService(destinationStore, nil, nil)
	importer.newIdentifier = func() (string, error) { return "imported-version", nil }
	importedAt := time.Date(2026, 8, 18, 19, 30, 0, 0, time.FixedZone("test", -7*60*60))
	importer.now = func() time.Time { return importedAt }
	imported, err := importer.Import(t.Context(), ImportRequest{SourcePath: artifactPath, Tag: "copied/base"})
	if err != nil {
		t.Fatal(err)
	}
	if imported.ID != "imported-version" || imported.Tag != "copied/base" || imported.Hash != sourceImage.Hash ||
		imported.Version != 1 || !imported.CreatedAt.Equal(importedAt.UTC()) || !imported.Managed {
		t.Fatalf("imported image = %#v", imported)
	}
	entries, err := os.ReadDir(filepath.Join(destinationStore.Dir(), "images"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".import-") {
			t.Fatalf("temporary import storage remains: %s", entry.Name())
		}
	}
}

func TestImageServiceStreamsExportAndImport(t *testing.T) {
	sourceStore := state.MustNew(t.TempDir())
	sourceDisk := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(sourceDisk, []byte("streamed image"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceImage, err := sourceStore.PublishImage(t.Context(), domain.Image{
		ID: "source-version", Tag: "stream/base", DiskPath: sourceDisk,
		Format: "raw", Arch: "x86_64", CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var stream bytes.Buffer
	service := NewImageService(sourceStore, nil, nil)
	result, err := service.Export(t.Context(), ExportRequest{Target: sourceImage.Tag, Destination: "-", Output: &stream})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Streamed || stream.Len() == 0 {
		t.Fatalf("stream export = %#v, %d bytes", result, stream.Len())
	}

	destinationStore := state.MustNew(t.TempDir())
	importer := NewImageService(destinationStore, nil, nil)
	importer.newIdentifier = func() (string, error) { return "stream-import", nil }
	imported, err := importer.Import(t.Context(), ImportRequest{SourcePath: "-", Input: bytes.NewReader(stream.Bytes())})
	if err != nil {
		t.Fatal(err)
	}
	if imported.Tag != sourceImage.Tag || imported.Hash != sourceImage.Hash {
		t.Fatalf("streamed import = %#v", imported)
	}
}

func TestImageServiceImportReportsMissingFile(t *testing.T) {
	service := NewImageService(state.MustNew(t.TempDir()), nil, nil)
	missing := filepath.Join(t.TempDir(), "missing.vmi")
	_, err := service.Import(t.Context(), ImportRequest{SourcePath: missing})
	want := "image artifact was not found\n  expected path: " + missing + "\n  hint: correct the artifact path or use '-' to read from standard input"
	if err == nil || err.Error() != want {
		t.Fatalf("Import() error = %q, want %q", err, want)
	}
}

func TestImageServiceExportRefusesExistingDestination(t *testing.T) {
	store := state.MustNew(t.TempDir())
	disk := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(disk, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	image, err := store.PublishImage(t.Context(), domain.Image{
		ID: "source-version", Tag: "base", DiskPath: disk,
		Format: "raw", Arch: "x86_64", CreatedAt: time.Now().UTC(),
	})

	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "existing.vmi")
	if err := os.WriteFile(destination, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewImageService(store, nil, nil)
	_, err = service.Export(t.Context(), ExportRequest{Target: image.Tag, Destination: destination})
	want := "image artifact destination already exists\n  image: base\n  destination: " + destination + "\n  hint: choose a different destination or remove the existing file"
	if err == nil || err.Error() != want {
		t.Fatalf("Export() error = %q, want %q", err, want)
	}
	data, readErr := os.ReadFile(destination)
	if readErr != nil || string(data) != "preserve" {
		t.Fatalf("existing destination = %q, %v", data, readErr)
	}
}

func TestImageServiceImportArtifactRejectsRemoteMetadataMismatch(t *testing.T) {
	store := state.MustNew(t.TempDir())
	disk := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(disk, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	image, err := store.PublishImage(t.Context(), domain.Image{
		ID: "source-version", Tag: "base", DiskPath: disk,
		Format: "raw", Arch: "x86_64", CreatedAt: time.Now().UTC(),
	})

	if err != nil {
		t.Fatal(err)
	}
	var artifact bytes.Buffer
	service := NewImageService(store, nil, nil)
	if _, err := service.ExportArtifact(t.Context(), image.Tag, &artifact); err != nil {
		t.Fatal(err)
	}

	destination := state.MustNew(t.TempDir())
	importer := NewImageService(destination, nil, nil)
	wantHash := "sha256:" + strings.Repeat("0", 64)
	_, err = importer.ImportArtifact(t.Context(), ArtifactImportRequest{
		Source: bytes.NewReader(artifact.Bytes()), SourceLabel: "registry.example/team/base:v1",
		ExpectedHash: wantHash,
	})
	want := "remote image metadata does not match its artifact\n  source: registry.example/team/base:v1\n  config hash: " + wantHash + "\n  artifact hash: " + image.Hash
	if err == nil || err.Error() != want {
		t.Fatalf("ImportArtifact() error = %q, want %q", err, want)
	}
	images, listErr := destination.ListImages(t.Context())
	if listErr != nil || len(images) != 0 {
		t.Fatalf("metadata mismatch published images = %#v, %v", images, listErr)
	}
	entries, readErr := os.ReadDir(filepath.Join(destination.Dir(), "images"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("metadata mismatch left artifacts: %#v", entries)
	}
}

func TestImageServiceTransferHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	service := NewImageService(state.MustNew(t.TempDir()), nil, nil)
	_, err := service.Import(ctx, ImportRequest{SourcePath: "-", Input: bytes.NewReader(nil)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Import() error = %v", err)
	}
}
