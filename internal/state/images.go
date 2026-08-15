package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/awrenn/vm/internal/domain"
)

// PublishImage copies a completed builder artifact into immutable state-owned
// storage before atomically advancing the image name to the new version.
func (s *Store) PublishImage(image domain.Image) (domain.Image, error) {
	source, err := os.Open(image.DiskPath)
	if err != nil {
		return domain.Image{}, fmt.Errorf("open built image artifact %q: %w", image.DiskPath, err)
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return domain.Image{}, fmt.Errorf("inspect built image artifact %q: %w", image.DiskPath, err)
	}
	if !info.Mode().IsRegular() {
		return domain.Image{}, fmt.Errorf("built image artifact %q is not a regular file", image.DiskPath)
	}
	if err := os.MkdirAll(filepath.Join(s.dir, "images"), 0o700); err != nil {
		return domain.Image{}, fmt.Errorf("create image storage: %w", err)
	}
	temporary, err := os.MkdirTemp(filepath.Join(s.dir, "images"), ".publish-")
	if err != nil {
		return domain.Image{}, fmt.Errorf("create temporary image storage: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(temporary)
		}
	}()
	extension := strings.TrimPrefix(strings.ToLower(image.Format), ".")
	if extension == "" || strings.ContainsAny(extension, `/\\`) {
		extension = "disk"
	}
	temporaryDisk := filepath.Join(temporary, "disk."+extension)
	destination, err := os.OpenFile(temporaryDisk, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return domain.Image{}, fmt.Errorf("create immutable image artifact: %w", err)
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(destination, hasher), source)
	if copyErr == nil {
		copyErr = destination.Sync()
	}
	if closeErr := destination.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return domain.Image{}, fmt.Errorf("publish immutable image artifact: %w", copyErr)
	}
	image.SizeBytes = written
	image.ContentDigest = "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	identity, err := json.Marshal(struct {
		ID              string
		Name            string
		ContentDigest   string
		Format          string
		Arch            string
		CPUs            int
		MemoryMiB       int
		BootOnceNetwork bool
		SSHUser         string
	}{image.ID, image.Tag, image.ContentDigest, image.Format, image.Arch, image.CPUs,
		image.MemoryMiB, image.BootOnceNetwork, image.SSHUser})
	if err != nil {
		return domain.Image{}, fmt.Errorf("encode image identity: %w", err)
	}
	versionHash := sha256.Sum256(identity)
	image.Hash = "sha256:" + hex.EncodeToString(versionHash[:])
	finalDirectory := filepath.Join(s.dir, "images", strings.TrimPrefix(image.Hash, "sha256:"))
	image.DiskPath = filepath.Join(finalDirectory, filepath.Base(temporaryDisk))
	image.Managed = true
	if err := syncDirectory(temporary); err != nil {
		return domain.Image{}, err
	}
	if err := os.Rename(temporary, finalDirectory); err != nil {
		return domain.Image{}, fmt.Errorf("publish image directory: %w", err)
	}
	cleanup = false
	if err := syncDirectory(filepath.Join(s.dir, "images")); err != nil {
		_ = os.RemoveAll(finalDirectory)
		return domain.Image{}, err
	}
	if err := s.AddImage(image); err != nil {
		_ = os.RemoveAll(finalDirectory)
		return domain.Image{}, err
	}
	published, err := s.ResolveImage(image.Hash)
	if err != nil {
		return domain.Image{}, fmt.Errorf("resolve published image: %w", err)
	}
	return published, nil
}

func (s *Store) VerifyImage(image domain.Image) error {
	if !image.Managed {
		info, err := os.Stat(image.DiskPath)
		if err != nil {
			return fmt.Errorf("legacy image %s version %d artifact is unavailable: %w", image.Tag, image.Version, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("legacy image %s version %d artifact is not a regular file", image.Tag, image.Version)
		}
		return nil
	}
	file, err := os.Open(image.DiskPath)
	if err != nil {
		return fmt.Errorf("image %s version %d artifact is unavailable: %w", image.Tag, image.Version, err)
	}
	defer file.Close()
	hasher := sha256.New()
	size, err := io.Copy(hasher, file)
	if err != nil {
		return fmt.Errorf("verify image %s version %d: %w", image.Tag, image.Version, err)
	}
	digest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if size != image.SizeBytes || digest != image.ContentDigest {
		return fmt.Errorf("image %s version %d artifact changed (hash %s)", image.Tag, image.Version, image.Hash)
	}
	return nil
}

func (s *Store) VerifyMachineImage(machine domain.Machine) error {
	if machine.BackingImageID == "" {
		return nil
	}
	images, err := s.ListImages()
	if err != nil {
		return err
	}
	for _, image := range images {
		if image.ID == machine.BackingImageID {
			return s.VerifyImage(image)
		}
	}
	return fmt.Errorf("machine %q backing image %s is missing", machine.Name, machine.BackingImageHash)
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open image storage for sync: %w", err)
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil && !errors.Is(err, os.ErrInvalid) {
		return fmt.Errorf("sync image storage: %w", err)
	}
	return nil
}
