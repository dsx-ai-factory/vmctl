package ociregistry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/imageartifact"
	"github.com/google/go-containerregistry/pkg/registry"
)

func TestServicePushPullAndTagReplacement(t *testing.T) {
	server := httptest.NewServer(registry.New())
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	reference, err := ParseReference(host+"/team/ubuntu-vm:v1", true)
	if err != nil {
		t.Fatal(err)
	}
	service := Service{}
	firstPath, firstHash := writeTestVMI(t, "first disk")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first, err := service.Push(ctx, reference, firstPath, firstHash, "x86_64", false)
	if err != nil {
		t.Fatal(err)
	}
	if first.ManifestDigest == "" || first.VMHash != firstHash || first.Arch != "x86_64" {
		t.Fatalf("push metadata = %#v", first)
	}
	repeated, err := service.Push(ctx, reference, firstPath, firstHash, "x86_64", false)
	if err != nil || repeated.ManifestDigest != first.ManifestDigest {
		t.Fatalf("repeated push = %#v, %v", repeated, err)
	}

	secondPath, secondHash := writeTestVMI(t, "different disk")
	if _, err := service.Push(ctx, reference, secondPath, secondHash, "x86_64", false); err == nil {
		t.Fatal("push moved an existing tag without replacement")
	} else {
		var conflict *TagConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("push error = %T %v", err, err)
		}
	}
	second, err := service.Push(ctx, reference, secondPath, secondHash, "x86_64", true)
	if err != nil || second.ManifestDigest == first.ManifestDigest {
		t.Fatalf("replacement push = %#v, %v", second, err)
	}

	pulledPath := filepath.Join(t.TempDir(), "pulled.vmi")
	pulled, err := service.Pull(ctx, reference, pulledPath)
	if err != nil {
		t.Fatal(err)
	}
	if pulled.VMHash != secondHash || pulled.ManifestDigest != second.ManifestDigest {
		t.Fatalf("pull metadata = %#v", pulled)
	}
	file, err := os.Open(pulledPath)
	if err != nil {
		t.Fatal(err)
	}
	image, _, readErr := imageartifact.Read(file, filepath.Join(t.TempDir(), "disk.raw"))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil || image.Hash != secondHash {
		t.Fatalf("pulled artifact = %#v, read=%v close=%v", image, readErr, closeErr)
	}
}

func writeTestVMI(t *testing.T, contents string) (string, string) {
	t.Helper()
	payload := bytes.Repeat([]byte(contents+"\x00"), 64)
	diskPath := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(diskPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	diskDigest := sha256.Sum256(payload)
	image := domain.Image{
		Tag: "ubuntu/worker", Version: 1, DiskPath: diskPath, Format: "raw",
		Arch: "x86_64", CPUs: 2, MemoryMiB: 2048, SizeBytes: int64(len(payload)),
		ContentDigest: fmt.Sprintf("sha256:%x", diskDigest), Managed: true,
		IdentityVersion: imageartifact.IdentityVersion, CreatedAt: time.Unix(0, 0).UTC(),
	}
	var err error
	image.Hash, err = imageartifact.Hash(image)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "image.vmi")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := imageartifact.Write(file, image)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("write test artifact: %v, %v", writeErr, closeErr)
	}
	return path, image.Hash
}
