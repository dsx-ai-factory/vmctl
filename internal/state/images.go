package state

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/imageartifact"
)

// PublishImage copies a completed builder artifact into immutable state-owned
// storage before atomically advancing the image name to the new version.
func (s *Store) PublishImage(image domain.Image) (domain.Image, error) {
	return s.publishImage(image, nil)
}

func (s *Store) PublishImportedImage(image domain.Image, replace bool) (domain.Image, error) {
	return s.publishImage(image, &replace)
}

func (s *Store) publishImage(image domain.Image, replace *bool) (domain.Image, error) {
	source, err := os.Open(image.DiskPath)
	if err != nil {
		return domain.Image{}, builtArtifactError(image.DiskPath, "missing or unreadable", err)
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return domain.Image{}, builtArtifactError(image.DiskPath, "cannot be inspected", err)
	}
	if !info.Mode().IsRegular() {
		return domain.Image{}, builtArtifactError(image.DiskPath, "expected a regular file", nil)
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
	if image.IdentityVersion == 0 {
		image.IdentityVersion = imageartifact.IdentityVersion
	}
	if image.IdentityVersion == imageartifact.IdentityVersion {
		calculated, hashErr := imageartifact.Hash(image)
		if hashErr != nil {
			return domain.Image{}, hashErr
		}
		if image.Hash != "" && image.Hash != calculated {
			return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image identity does not match its artifact", Fields: []diagnostic.Field{{Label: "expected hash", Value: image.Hash}, {Label: "observed hash", Value: calculated}}}
		}
		image.Hash = calculated
	} else if image.IdentityVersion != 1 || image.Hash == "" {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image identity version is unsupported", Fields: []diagnostic.Field{{Label: "identity version", Value: fmt.Sprint(image.IdentityVersion)}}}
	}
	finalDirectory := filepath.Join(s.dir, "images", strings.TrimPrefix(image.Hash, "sha256:"))
	image.DiskPath = filepath.Join(finalDirectory, filepath.Base(temporaryDisk))
	image.Managed = true
	if err := syncDirectory(temporary); err != nil {
		return domain.Image{}, err
	}
	createdArtifact := false
	if err := os.Rename(temporary, finalDirectory); err != nil {
		if _, statErr := os.Stat(finalDirectory); statErr != nil {
			return domain.Image{}, fmt.Errorf("publish image directory: %w", err)
		}
		if verifyErr := verifyDiskFile(image.DiskPath, image.SizeBytes, image.ContentDigest); verifyErr != nil {
			return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "existing image artifact conflicts with published content", Fields: []diagnostic.Field{{Label: "hash", Value: image.Hash}, {Label: "expected path", Value: image.DiskPath}}, Hint: "preserve the existing artifact and inspect the state directory", Cause: verifyErr}
		}
	} else {
		createdArtifact = true
		cleanup = false
	}
	if err := syncDirectory(filepath.Join(s.dir, "images")); err != nil {
		if createdArtifact {
			_ = os.RemoveAll(finalDirectory)
		}
		return domain.Image{}, err
	}
	var addErr error
	if replace == nil {
		addErr = s.AddImage(image)
	} else {
		_, addErr = s.AddImportedImage(image, *replace)
	}
	if addErr != nil {
		if createdArtifact {
			_ = os.RemoveAll(finalDirectory)
		}
		return domain.Image{}, addErr
	}
	published, err := s.ResolveImage(image.Tag)
	if err != nil {
		return domain.Image{}, fmt.Errorf("resolve published image: %w", err)
	}
	return published, nil
}

func verifyDiskFile(path string, expectedSize int64, expectedDigest string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hasher := sha256.New()
	size, err := io.Copy(hasher, file)
	if err != nil {
		return err
	}
	digest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if size != expectedSize || digest != expectedDigest {
		return fmt.Errorf("disk content is %d bytes with digest %s", size, digest)
	}
	return nil
}

func (s *Store) VerifyImage(image domain.Image) error {
	if !image.Managed {
		info, err := os.Stat(image.DiskPath)
		if err != nil {
			return imageArtifactUnavailable(image, "legacy image artifact is unavailable", "restore the legacy image file or recreate the image", err)
		}
		if !info.Mode().IsRegular() {
			return imageArtifactUnavailable(image, "legacy image artifact has the wrong type", "restore the legacy image file or recreate the image", nil)
		}
		return nil
	}
	file, err := os.Open(image.DiskPath)
	if err != nil {
		return imageArtifactUnavailable(image, "managed image artifact is unavailable", "rebuild the image or recreate this version", err)
	}
	defer file.Close()
	hasher := sha256.New()
	size, err := io.Copy(hasher, file)
	if err != nil {
		return imageArtifactUnavailable(image, "managed image artifact could not be verified", "rebuild the image or recreate this version", err)
	}
	digest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if size != image.SizeBytes || digest != image.ContentDigest {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "managed image artifact failed integrity verification", Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "version", Value: fmt.Sprint(image.Version)}, {Label: "hash", Value: image.Hash}, {Label: "expected path", Value: image.DiskPath}, {Label: "expected size", Value: fmt.Sprint(image.SizeBytes)}, {Label: "observed size", Value: fmt.Sprint(size)}, {Label: "expected digest", Value: image.ContentDigest}, {Label: "observed digest", Value: digest}}, Hint: "rebuild the image or recreate this version"}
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
	return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "machine backing image record is missing", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "image hash", Value: machine.BackingImageHash}}, Hint: "restore the image state record or recreate the machine"}
}

func builtArtifactError(path, problem string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "built image artifact is invalid", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "problem", Value: problem}}, Hint: "inspect the image builder output", Cause: cause}
}

func imageArtifactUnavailable(image domain.Image, summary, hint string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "version", Value: fmt.Sprint(image.Version)}, {Label: "hash", Value: image.Hash}, {Label: "expected path", Value: image.DiskPath}}, Hint: hint, Cause: cause}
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
