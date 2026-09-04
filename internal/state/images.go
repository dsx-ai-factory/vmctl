// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/contextio"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/imageartifact"
	"github.com/nvidia-dev/vmctl/internal/sparsefile"
)

// PublishImage copies a completed builder artifact into immutable state-owned
// storage before atomically advancing the image name to the new version.
func (s *Store) PublishImage(ctx context.Context, image domain.Image) (domain.Image, error) {
	return s.publishImage(ctx, image, nil, false)
}

func (s *Store) PublishImportedImage(ctx context.Context, image domain.Image, replace bool) (domain.Image, error) {
	return s.publishImage(ctx, image, &replace, false)
}

// PublishImageArtifact installs an immutable layer without adding a local image
// name. Layered imports use it for ancestors before publishing the selected top
// layer into the image catalog.
func (s *Store) PublishImageArtifact(ctx context.Context, image domain.Image) (domain.Image, error) {
	return s.publishImage(ctx, image, nil, true)
}

func (s *Store) publishImage(ctx context.Context, image domain.Image, replace *bool, artifactOnly bool) (_ domain.Image, returnErr error) {
	if err := ctx.Err(); err != nil {
		return domain.Image{}, err
	}
	source, err := os.Open(image.DiskPath)
	if err != nil {
		return domain.Image{}, builtArtifactError(image.DiskPath, "missing or unreadable", err)
	}
	sourceOpen := true
	defer func() {
		if sourceOpen {
			returnErr = diagnostic.WithRelated(returnErr, source.Close())
		}
	}()
	info, err := source.Stat()
	if err != nil {
		return domain.Image{}, builtArtifactError(image.DiskPath, "cannot be inspected", err)
	}
	if !info.Mode().IsRegular() {
		return domain.Image{}, builtArtifactError(image.DiskPath, "expected a regular file", nil)
	}
	imageStorage := filepath.Join(s.dir, "images")
	if err := action.Do(ctx, "create image storage directory", func() error {
		return os.MkdirAll(imageStorage, 0o700)
	}); err != nil {
		return domain.Image{}, fmt.Errorf("create image storage: %w", err)
	}
	temporary, err := action.DoValue(ctx, "create temporary image publication directory", func() (string, error) {
		return os.MkdirTemp(imageStorage, ".publish-")
	})
	if err != nil {
		if temporary != "" {
			err = diagnostic.WithRelated(err, action.Do(context.WithoutCancel(ctx), "remove unacknowledged image publication directory", func() error {
				return os.RemoveAll(temporary)
			}))
		}
		return domain.Image{}, fmt.Errorf("create temporary image storage: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			cleanupErr := action.Do(context.WithoutCancel(ctx), "remove temporary image publication directory", func() error {
				return os.RemoveAll(temporary)
			})
			if cleanupErr != nil {
				failure := imageStorageCleanupError(temporary, cleanupErr)
				if returnErr == nil {
					returnErr = failure
				} else {
					returnErr = diagnostic.WithRelated(returnErr, failure)
				}
			}
		}
	}()
	extension := strings.TrimPrefix(strings.ToLower(image.Format), ".")
	if extension == "" || strings.ContainsAny(extension, `/\\`) {
		extension = "disk"
	}
	temporaryDisk := filepath.Join(temporary, "disk."+extension)
	destination, err := os.OpenFile(temporaryDisk, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- temporaryDisk is derived from the private store staging directory and a sanitized extension
	if err != nil {
		return domain.Image{}, fmt.Errorf("create immutable image artifact: %w", err)
	}
	hasher := sha256.New()
	sparseDestination := sparsefile.NewWriter(destination)
	written, copyErr := contextio.Copy(ctx, io.MultiWriter(sparseDestination, hasher), source)
	if copyErr == nil {
		copyErr = sparseDestination.Finish()
	}
	if closeErr := source.Close(); copyErr == nil {
		copyErr = closeErr
	} else if closeErr != nil {
		copyErr = errors.Join(copyErr, closeErr)
	}
	sourceOpen = false
	if copyErr == nil {
		copyErr = destination.Sync()
	}
	if closeErr := destination.Close(); copyErr == nil {
		copyErr = closeErr
	} else if closeErr != nil {
		copyErr = errors.Join(copyErr, closeErr)
	}
	if copyErr != nil {
		return domain.Image{}, fmt.Errorf("publish immutable image artifact: %w", copyErr)
	}
	image.SizeBytes = written
	image.ContentDigest = "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if image.IdentityVersion == 0 {
		image.IdentityVersion = imageartifact.IdentityVersion
	}
	if image.IdentityVersion == imageartifact.IdentityVersion || image.IdentityVersion == imageartifact.LayeredIdentityVersion || image.IdentityVersion == imageartifact.LegacyIdentityVersion {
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
	if err := action.Do(ctx, "sync temporary image publication", func() error {
		return syncDirectory(temporary)
	}); err != nil {
		return domain.Image{}, err
	}
	createdArtifact := false
	if err := action.Do(ctx, "publish immutable image artifact", func() error {
		return os.Rename(temporary, finalDirectory)
	}); err != nil {
		if _, statErr := os.Stat(finalDirectory); statErr != nil {
			return domain.Image{}, fmt.Errorf("publish image directory: %w", err)
		}
		if verifyErr := verifyDiskFile(ctx, image.DiskPath, image.SizeBytes, image.ContentDigest); verifyErr != nil {
			return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "existing image artifact conflicts with published content", Fields: []diagnostic.Field{{Label: "hash", Value: image.Hash}, {Label: "expected path", Value: image.DiskPath}}, Hint: "preserve the existing artifact and inspect the state directory", Cause: verifyErr}
		}
	} else {
		createdArtifact = true
		cleanup = false
	}
	if err := action.Do(ctx, "sync published image storage", func() error {
		return syncDirectory(imageStorage)
	}); err != nil {
		if createdArtifact {
			err = diagnostic.WithRelated(err, action.Do(context.WithoutCancel(ctx), "roll back published image artifact", func() error {
				return removePublishedImage(finalDirectory)
			}))
		}
		return domain.Image{}, err
	}
	var addErr error
	if artifactOnly {
		addErr = s.addImageArtifact(ctx, image)
	} else if replace == nil {
		addErr = s.addBuiltImage(ctx, image)
	} else {
		_, addErr = s.AddImportedImage(ctx, image, *replace)
	}
	if addErr != nil {
		if artifactOnly {
			if createdArtifact {
				addErr = diagnostic.WithRelated(addErr, action.Do(context.WithoutCancel(ctx), "roll back published image artifact", func() error {
					return removePublishedImage(finalDirectory)
				}))
			}
			return domain.Image{}, addErr
		}
		published, resolveErr := s.ResolveImage(ctx, image.Tag)
		if resolveErr == nil && published.ID == image.ID && published.Hash == image.Hash {
			return published, nil
		}
		if createdArtifact {
			addErr = diagnostic.WithRelated(addErr, action.Do(context.WithoutCancel(ctx), "roll back published image artifact", func() error {
				return removePublishedImage(finalDirectory)
			}))
		}
		return domain.Image{}, addErr
	}
	if artifactOnly {
		return image, nil
	}
	published, err := s.ResolveImage(ctx, image.Tag)
	if err != nil {
		return domain.Image{}, fmt.Errorf("resolve published image: %w", err)
	}
	return published, nil
}

func (s *Store) addImageArtifact(ctx context.Context, image domain.Image) error {
	return s.write(ctx, "add image artifact state", func(conn *sql.Conn) error {
		if err := validateImageArtifactCollision(ctx, conn, image); err != nil {
			return err
		}
		if err := insertImageArtifact(ctx, conn, image); err != nil {
			return fmt.Errorf("add image artifact %q: %w", image.Hash, err)
		}
		return nil
	})
}

func verifyDiskFile(ctx context.Context, path string, expectedSize int64, expectedDigest string) error {
	file, err := os.Open(path) // #nosec G304 -- path is the managed disk path being verified against stored size and digest metadata
	if err != nil {
		return err
	}
	hasher := sha256.New()
	size, err := contextio.Copy(ctx, hasher, file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	} else if closeErr != nil {
		err = errors.Join(err, closeErr)
	}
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
	return s.VerifyImageContext(context.Background(), image)
}

// VerifyImageContext verifies one image artifact while observing request
// cancellation between disk reads.
func (s *Store) VerifyImageContext(ctx context.Context, image domain.Image) error {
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
	hasher := sha256.New()
	size, err := contextio.Copy(ctx, hasher, file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	} else if closeErr != nil {
		err = errors.Join(err, closeErr)
	}
	if err != nil {
		return imageArtifactUnavailable(image, "managed image artifact could not be verified", "rebuild the image or recreate this version", err)
	}
	digest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if size != image.SizeBytes || digest != image.ContentDigest {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "managed image artifact failed integrity verification", Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "version", Value: fmt.Sprint(image.Version)}, {Label: "hash", Value: image.Hash}, {Label: "expected path", Value: image.DiskPath}, {Label: "expected size", Value: fmt.Sprint(image.SizeBytes)}, {Label: "observed size", Value: fmt.Sprint(size)}, {Label: "expected digest", Value: image.ContentDigest}, {Label: "observed digest", Value: digest}}, Hint: "rebuild the image or recreate this version"}
	}
	return nil
}

func (s *Store) VerifyMachineImage(ctx context.Context, machine domain.Machine) error {
	if machine.BackingImageID == "" {
		return nil
	}
	images, err := s.ListImages(ctx)
	if err != nil {
		return err
	}
	for _, image := range images {
		if image.ID == machine.BackingImageID {
			chain, err := s.ResolveImageChain(ctx, image)
			if err != nil {
				return err
			}
			for _, artifact := range chain {
				if err := s.VerifyImageContext(ctx, artifact); err != nil {
					return err
				}
			}
			return nil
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
	directory, err := os.Open(path) // #nosec G304 -- path is the managed image store directory being durably synchronized
	if err != nil {
		return fmt.Errorf("open image storage for sync: %w", err)
	}
	syncErr := directory.Sync()
	if errors.Is(syncErr, os.ErrInvalid) {
		syncErr = nil
	}
	closeErr := directory.Close()
	if syncErr != nil {
		return errors.Join(fmt.Errorf("sync image storage: %w", syncErr), closeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close image storage after sync: %w", closeErr)
	}
	return nil
}

func imageStorageCleanupError(path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary image storage could not be removed", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause}
}

func removePublishedImage(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "published image rollback failed", Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "possible artifact state", Value: "present without saved image state"}}, Hint: "inspect image storage before retrying", Cause: err}
	}
	return nil
}

type ImageInUseError struct {
	Target   string
	Machines []identifier.Candidate
}

func (e *ImageInUseError) Error() string {
	return fmt.Sprintf("%s: %q is referenced by %d machine(s)", ErrImageInUse, e.Target, len(e.Machines))
}

func (e *ImageInUseError) Unwrap() error { return ErrImageInUse }

func (s *Store) AddImage(ctx context.Context, image domain.Image) error {
	return s.write(ctx, "add image state", func(conn *sql.Conn) error {
		return addImageVersion(ctx, conn, image)
	})
}

// addBuiltImage repeats the legacy-image dependency guard in the same write
// transaction that publishes the new catalog version. CheckImageBuild remains
// the early, read-only preflight; this is the authoritative apply-time check.
func (s *Store) addBuiltImage(ctx context.Context, image domain.Image) error {
	return s.write(ctx, "add built image state", func(conn *sql.Conn) error {
		images, err := listImages(ctx, conn)
		if err != nil {
			return err
		}
		machines, err := listMachines(ctx, conn)
		if err != nil {
			return err
		}
		if err := checkImageBuildSafety(image.Tag, images, machines); err != nil {
			return err
		}
		for _, existing := range images {
			if existing.ID != image.ID {
				continue
			}
			if existing.Tag == image.Tag && existing.Hash == image.Hash {
				return validateImageArtifactCollision(ctx, conn, image)
			}
			return &diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "image version identity is already in use",
				Fields: []diagnostic.Field{{Label: "image ID", Value: image.ID}, {Label: "requested image", Value: image.Tag}, {Label: "saved image", Value: existing.Tag}},
				Hint:   "retry with a new image build identity",
			}
		}
		return addImageVersion(ctx, conn, image)
	})
}

// AddImportedImage publishes one local name version without moving an existing
// name unless replace is explicit. It reports false for an idempotent import of
// the artifact already selected by that name.
func (s *Store) AddImportedImage(ctx context.Context, image domain.Image, replace bool) (bool, error) {
	added := false
	err := s.write(ctx, "add imported image state", func(conn *sql.Conn) error {
		if err := validateImageArtifactCollision(ctx, conn, image); err != nil {
			return err
		}
		var currentHash string
		err := conn.QueryRowContext(ctx, `SELECT v.artifact_hash
FROM image_tags t JOIN image_versions v ON v.id = t.version_id WHERE t.name = ?`, image.Tag).Scan(&currentHash)
		if err == nil {
			if currentHash == image.Hash {
				return nil
			}
			if !replace {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "image name already points to a different artifact", Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "current hash", Value: currentHash}, {Label: "imported hash", Value: image.Hash}}, Hint: fmt.Sprintf("use '--replace' to publish the import as the next version of %q", image.Tag)}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("inspect image name %q: %w", image.Tag, err)
		}
		if err := addImageVersion(ctx, conn, image); err != nil {
			return err
		}
		added = true
		return nil
	})
	return added, err
}

// TagImage atomically resolves source and advances target to the same immutable
// artifact. Reapplying a target that already selects the artifact is a no-op.
func (s *Store) TagImage(ctx context.Context, source, target, id string, createdAt time.Time) (domain.Image, error) {
	var tagged domain.Image
	err := s.write(ctx, "tag image state", func(conn *sql.Conn) error {
		images, err := listImages(ctx, conn)
		if err != nil {
			return err
		}
		resolved, err := resolveImageFromList(source, images)
		if err != nil {
			return err
		}
		for _, image := range images {
			if image.Tag == target && image.Current && image.Hash == resolved.Hash {
				tagged = image
				return nil
			}
		}
		tagged = resolved
		tagged.ID = id
		tagged.Tag = target
		tagged.Version = 0
		tagged.Current = true
		tagged.CreatedAt = createdAt
		if err := conn.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) + 1
FROM image_versions WHERE name = ?`, target).Scan(&tagged.Version); err != nil {
			return fmt.Errorf("allocate image %q version: %w", target, err)
		}
		return addImageVersion(ctx, conn, tagged)
	})
	return tagged, err
}

func addImageVersion(ctx context.Context, conn *sql.Conn, image domain.Image) error {
	if image.Version == 0 {
		if err := conn.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) + 1
FROM image_versions WHERE name = ?`, image.Tag).Scan(&image.Version); err != nil {
			return fmt.Errorf("allocate image %q version: %w", image.Tag, err)
		}
	}
	if image.Hash == "" {
		image.Hash = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(image.ID)))
	}
	if image.IdentityVersion == 0 {
		image.IdentityVersion = 1
	}
	if err := validateImageArtifactCollision(ctx, conn, image); err != nil {
		return err
	}
	if err := insertImage(ctx, conn, image); err != nil {
		return fmt.Errorf("add image %q: %w", image.Tag, err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO image_tags (name, version_id, updated_at)
VALUES (?, ?, ?) ON CONFLICT(name) DO UPDATE SET version_id = excluded.version_id,
updated_at = excluded.updated_at`, image.Tag, image.ID, formatTime(image.CreatedAt)); err != nil {
		return fmt.Errorf("tag image %q: %w", image.Tag, err)
	}
	return nil
}

func (s *Store) ListImages(ctx context.Context) ([]domain.Image, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.Image, error) { return listImages(ctx, r) })
}

func (s *Store) ListImageArtifacts(ctx context.Context) ([]domain.Image, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.Image, error) { return listImageArtifacts(ctx, r) })
}

func listImageArtifacts(ctx context.Context, r sqlRunner) ([]domain.Image, error) {
	rows, err := r.QueryContext(ctx, `SELECT hash, disk_path, format, arch, cpu_model, cpus,
memory_mib, boot_once_network, ssh_user, probes_json, size_bytes, content_digest,
parent_hash, virtual_size_bytes, managed, identity_version
FROM image_artifacts ORDER BY hash`)
	if err != nil {
		return nil, fmt.Errorf("query image artifacts: %w", err)
	}
	var artifacts []domain.Image
	for rows.Next() {
		var artifact domain.Image
		var bootOnce, managed int
		var probes, parentHash sql.NullString
		if err := rows.Scan(&artifact.Hash, &artifact.DiskPath, &artifact.Format, &artifact.Arch,
			&artifact.CPUModel, &artifact.CPUs, &artifact.MemoryMiB, &bootOnce, &artifact.SSHUser, &probes,
			&artifact.SizeBytes, &artifact.ContentDigest, &parentHash, &artifact.VirtualSizeBytes,
			&managed, &artifact.IdentityVersion); err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode image artifact row: %w", err)), rows)
		}
		artifact.BootOnceNetwork = bootOnce != 0
		artifact.Managed = managed != 0
		artifact.ParentHash = parentHash.String
		if err := decodeOptionalJSON(probes, &artifact.Probes); err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode image artifact %q probes: %w", artifact.Hash, err)), rows)
		}
		artifacts = append(artifacts, artifact)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close image artifact rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read image artifacts: %w", err)
	}
	return artifacts, nil
}

// ResolveImageChain returns immutable artifacts from the root through image.
func (s *Store) ResolveImageChain(ctx context.Context, image domain.Image) ([]domain.Image, error) {
	artifacts, err := s.ListImageArtifacts(ctx)
	if err != nil {
		return nil, err
	}
	byHash := make(map[string]domain.Image, len(artifacts))
	for _, artifact := range artifacts {
		byHash[artifact.Hash] = artifact
	}
	current := image.Hash
	seen := make(map[string]struct{}, len(artifacts))
	chain := make([]domain.Image, 0, 1)
	for current != "" {
		if _, duplicate := seen[current]; duplicate {
			return nil, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image layer chain contains a cycle", Fields: []diagnostic.Field{{Label: "image hash", Value: image.Hash}, {Label: "repeated parent", Value: current}}, Hint: "preserve the state database and inspect the image artifact references"}
		}
		seen[current] = struct{}{}
		artifact, found := byHash[current]
		if !found {
			return nil, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image layer parent record is missing", Fields: []diagnostic.Field{{Label: "image hash", Value: image.Hash}, {Label: "missing artifact", Value: current}}, Hint: "restore the image artifact state or pull the image again"}
		}
		chain = append(chain, artifact)
		current = artifact.ParentHash
	}
	for left, right := 0, len(chain)-1; left < right; left, right = left+1, right-1 {
		chain[left], chain[right] = chain[right], chain[left]
	}
	return chain, nil
}

func (s *Store) ResolveImage(ctx context.Context, target string) (domain.Image, error) {
	images, err := s.ListImages(ctx)
	if err != nil {
		return domain.Image{}, err
	}
	return resolveImageFromList(target, images)
}

func resolveImageFromList(target string, images []domain.Image) (domain.Image, error) {
	for _, image := range images {
		if image.Tag == target && image.Current {
			return image, nil
		}
	}
	candidate, err := resolveImageVersionCandidate(target, images)
	if err != nil {
		return domain.Image{}, resourceLookupError("image", target, "hash", "image list", err)
	}
	var matches []domain.Image
	for _, image := range images {
		if strings.TrimPrefix(strings.ToLower(image.Hash), "sha256:") == candidate.ID {
			matches = append(matches, image)
		}
	}
	if len(matches) != 0 {
		sort.SliceStable(matches, func(i, j int) bool {
			if matches[i].Current != matches[j].Current {
				return matches[i].Current
			}
			if !matches[i].CreatedAt.Equal(matches[j].CreatedAt) {
				return matches[i].CreatedAt.After(matches[j].CreatedAt)
			}
			return matches[i].Version > matches[j].Version
		})
		return matches[0], nil
	}
	return domain.Image{}, resourceLookupError("image", target, "hash", "image list", identifier.ErrNotFound)
}

// CheckImageBuild prevents a legacy, externally-owned artifact from being
// overwritten by a builder while an existing machine still depends on it.
func (s *Store) CheckImageBuild(ctx context.Context, name string) error {
	images, err := s.ListImages(ctx)
	if err != nil {
		return err
	}
	machines, err := s.List(ctx)
	if err != nil {
		return err
	}
	return checkImageBuildSafety(name, images, machines)
}

func checkImageBuildSafety(name string, images []domain.Image, machines []domain.Machine) error {
	legacy := make(map[string]domain.Image)
	for _, image := range images {
		if !image.Managed {
			legacy[image.ID] = image
		}
	}
	for _, machine := range machines {
		if image, used := legacy[machine.BackingImageID]; used {
			return &diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "image cannot be built while a machine uses a legacy image",
				Fields: []diagnostic.Field{
					{Label: "requested image", Value: name}, {Label: "dependent machine", Value: machine.Name},
					{Label: "legacy image", Value: image.Tag}, {Label: "legacy version", Value: fmt.Sprint(image.Version)},
					{Label: "legacy artifact", Value: image.DiskPath},
				},
				Hint: "destroy the machine before building the image",
			}
		}
	}
	return nil
}

func (s *Store) RemoveImage(ctx context.Context, target string) ([]domain.Image, error) {
	return s.RemoveImageIf(ctx, target, nil)
}

// InspectImageRemoval resolves the exact image versions and dependent machines
// that removal would affect without mutating the catalog.
func (s *Store) InspectImageRemoval(ctx context.Context, target string) ([]domain.Image, []identifier.Candidate, error) {
	type result struct {
		images   []domain.Image
		blockers []identifier.Candidate
	}
	inspected, err := readStore(ctx, s, func(runner sqlRunner) (result, error) {
		images, err := listImages(ctx, runner)
		if err != nil {
			return result{}, err
		}
		machines, err := listMachines(ctx, runner)
		if err != nil {
			return result{}, err
		}
		removed, _, err := resolveImageRemoval(target, images)
		if err != nil {
			return result{}, err
		}
		return result{images: removed, blockers: imageRemovalBlockers(removed, machines)}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return inspected.images, inspected.blockers, nil
}

// RemoveImageIf repeats resolution and dependency inspection inside the write
// transaction, then invokes check before deleting any catalog record.
func (s *Store) RemoveImageIf(ctx context.Context, target string, check func([]domain.Image, []identifier.Candidate) error) ([]domain.Image, error) {
	var removed []domain.Image
	err := s.write(ctx, "remove image state", func(conn *sql.Conn) error {
		images, err := listImages(ctx, conn)
		if err != nil {
			return err
		}
		var deletingByName bool
		removed, deletingByName, err = resolveImageRemoval(target, images)
		if err != nil {
			return err
		}
		machines, err := listMachines(ctx, conn)
		if err != nil {
			return err
		}
		blockers := imageRemovalBlockers(removed, machines)
		if check != nil {
			if err := check(removed, blockers); err != nil {
				return err
			}
		}
		if len(blockers) != 0 {
			return imageInUseDiagnostic(target, blockers)
		}
		deleteTagsSQL := `DELETE FROM image_tags
WHERE version_id IN (` + placeholders(len(removed)) + `)` // #nosec G202 -- placeholders emits only a fixed count of SQL parameter markers
		if _, err := conn.ExecContext(ctx, deleteTagsSQL, imageIDs(removed)...); err != nil {
			return fmt.Errorf("untag image %q: %w", target, err)
		}
		deleteVersionsSQL := `DELETE FROM image_versions
WHERE id IN (` + placeholders(len(removed)) + `)` // #nosec G202 -- placeholders emits only a fixed count of SQL parameter markers
		if _, err := conn.ExecContext(ctx, deleteVersionsSQL, imageIDs(removed)...); err != nil {
			return fmt.Errorf("remove image %q: %w", target, err)
		}
		if !deletingByName {
			names := make(map[string]struct{}, len(removed))
			for _, image := range removed {
				names[image.Tag] = struct{}{}
			}
			for name := range names {
				if _, err := conn.ExecContext(ctx, `INSERT INTO image_tags (name, version_id, updated_at)
SELECT name, id, created_at FROM image_versions WHERE name = ? ORDER BY version DESC LIMIT 1
				ON CONFLICT(name) DO UPDATE SET version_id = excluded.version_id, updated_at = excluded.updated_at`, name); err != nil {
					return fmt.Errorf("retag image %q: %w", name, err)
				}
			}
		}
		return nil
	})
	return removed, err
}

func (s *Store) PruneImages(ctx context.Context) ([]domain.Image, error) {
	return s.PruneImagesIf(ctx, nil)
}

// InspectImagePrune returns the exact unused non-current versions a prune
// would remove without mutating the catalog.
func (s *Store) InspectImagePrune(ctx context.Context) ([]domain.Image, error) {
	return readStore(ctx, s, func(runner sqlRunner) ([]domain.Image, error) {
		images, err := listImages(ctx, runner)
		if err != nil {
			return nil, err
		}
		machines, err := listMachines(ctx, runner)
		if err != nil {
			return nil, err
		}
		return prunableImages(images, machines), nil
	})
}

// PruneImagesIf repeats candidate inspection inside the write transaction and
// invokes check before deleting any version.
func (s *Store) PruneImagesIf(ctx context.Context, check func([]domain.Image) error) ([]domain.Image, error) {
	var removed []domain.Image
	err := s.write(ctx, "prune image state", func(conn *sql.Conn) error {
		images, err := listImages(ctx, conn)
		if err != nil {
			return err
		}
		machines, err := listMachines(ctx, conn)
		if err != nil {
			return err
		}
		removed = prunableImages(images, machines)
		if check != nil {
			if err := check(removed); err != nil {
				return err
			}
		}
		for _, image := range removed {
			if _, err := conn.ExecContext(ctx, `DELETE FROM image_versions WHERE id = ?`, image.ID); err != nil {
				return fmt.Errorf("prune image %q: %w", image.Tag, err)
			}
		}
		return nil
	})
	return removed, err
}

func resolveImageRemoval(target string, images []domain.Image) ([]domain.Image, bool, error) {
	var removed []domain.Image
	for _, image := range images {
		if image.Tag == target {
			removed = append(removed, image)
		}
	}
	if len(removed) != 0 {
		return removed, true, nil
	}
	candidate, err := resolveImageVersionCandidate(target, images)
	if err != nil {
		return nil, false, err
	}
	for _, image := range images {
		if strings.TrimPrefix(strings.ToLower(image.Hash), "sha256:") == candidate.ID {
			removed = append(removed, image)
		}
	}
	return removed, false, nil
}

func imageRemovalBlockers(images []domain.Image, machines []domain.Machine) []identifier.Candidate {
	ids := make(map[string]struct{}, len(images))
	for _, image := range images {
		ids[image.ID] = struct{}{}
	}
	var blockers []identifier.Candidate
	for _, machine := range machines {
		if _, used := ids[machine.BackingImageID]; used {
			blockers = append(blockers, identifier.Candidate{ID: machine.ID, Name: machine.Name})
		}
	}
	sort.Slice(blockers, func(i, j int) bool { return blockers[i].Name < blockers[j].Name })
	return blockers
}

func imageInUseDiagnostic(target string, blockers []identifier.Candidate) error {
	cause := &ImageInUseError{Target: target, Machines: blockers}
	lines := make([]string, 0, len(blockers))
	for _, blocker := range blockers {
		lines = append(lines, fmt.Sprintf("%s  %s", shortReference(blocker.ID), blocker.Name))
	}
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "image cannot be removed while machines use it", Fields: []diagnostic.Field{{Label: "requested image", Value: target}, {Label: "dependent machines", Lines: lines}}, Hint: fmt.Sprintf("remove the machines first, or use 'vm rmi --force %s'", target), Cause: cause}
}

func prunableImages(images []domain.Image, machines []domain.Machine) []domain.Image {
	usedVersions := make(map[string]struct{}, len(machines))
	for _, machine := range machines {
		if machine.BackingImageID != "" {
			usedVersions[machine.BackingImageID] = struct{}{}
		}
	}
	var result []domain.Image
	for _, image := range images {
		if image.Current {
			continue
		}
		if _, used := usedVersions[image.ID]; used {
			continue
		}
		result = append(result, image)
	}
	return result
}

func resolveImageVersionCandidate(target string, images []domain.Image) (identifier.Candidate, error) {
	target = strings.TrimPrefix(strings.ToLower(target), "sha256:")
	items := make([]identifier.Candidate, 0, len(images))
	seen := make(map[string]struct{}, len(images))
	for _, image := range images {
		hash := strings.TrimPrefix(strings.ToLower(image.Hash), "sha256:")
		if _, exists := seen[hash]; exists {
			continue
		}
		seen[hash] = struct{}{}
		items = append(items, identifier.Candidate{ID: hash, Name: fmt.Sprintf("%s:v%d", image.Tag, image.Version)})
	}
	return identifier.Resolve(target, items)
}

func validateImageArtifactCollision(ctx context.Context, conn *sql.Conn, image domain.Image) error {
	var existing domain.Image
	var bootOnce, managed int
	var probes, parentHash sql.NullString
	err := conn.QueryRowContext(ctx, `SELECT disk_path, format, arch, cpu_model, cpus,
	memory_mib, boot_once_network, ssh_user, probes_json, size_bytes, content_digest,
	parent_hash, virtual_size_bytes, managed, identity_version
	FROM image_artifacts WHERE hash = ?`, image.Hash).Scan(
		&existing.DiskPath, &existing.Format, &existing.Arch, &existing.CPUModel, &existing.CPUs,
		&existing.MemoryMiB, &bootOnce, &existing.SSHUser, &probes, &existing.SizeBytes,
		&existing.ContentDigest, &parentHash, &existing.VirtualSizeBytes, &managed,
		&existing.IdentityVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect image artifact %q: %w", image.Hash, err)
	}
	existing.BootOnceNetwork, existing.Managed = bootOnce != 0, managed != 0
	existing.ParentHash = parentHash.String
	if err := decodeOptionalJSON(probes, &existing.Probes); err != nil {
		return stateDecodeError(fmt.Errorf("decode image artifact %q probes: %w", image.Hash, err))
	}
	left, err := json.Marshal(struct {
		Format           string
		Arch             string
		CPUModel         string
		CPUs             int
		MemoryMiB        int
		BootOnceNetwork  bool
		SSHUser          string
		Probes           *domain.ProbeRegistration
		SizeBytes        int64
		ContentDigest    string
		ParentHash       string
		VirtualSizeBytes int64
		Managed          bool
		IdentityVersion  int
	}{image.Format, image.Arch, image.CPUModel, image.CPUs, image.MemoryMiB, image.BootOnceNetwork,
		image.SSHUser, image.Probes, image.SizeBytes, image.ContentDigest, image.ParentHash,
		image.VirtualSizeBytes, image.Managed, image.IdentityVersion})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "image artifact identity could not be compared", Fields: []diagnostic.Field{{Label: "hash", Value: image.Hash}, {Label: "side", Value: "requested image"}}, Cause: err}
	}
	right, err := json.Marshal(struct {
		Format           string
		Arch             string
		CPUModel         string
		CPUs             int
		MemoryMiB        int
		BootOnceNetwork  bool
		SSHUser          string
		Probes           *domain.ProbeRegistration
		SizeBytes        int64
		ContentDigest    string
		ParentHash       string
		VirtualSizeBytes int64
		Managed          bool
		IdentityVersion  int
	}{existing.Format, existing.Arch, existing.CPUModel, existing.CPUs, existing.MemoryMiB, existing.BootOnceNetwork,
		existing.SSHUser, existing.Probes, existing.SizeBytes, existing.ContentDigest,
		existing.ParentHash, existing.VirtualSizeBytes, existing.Managed, existing.IdentityVersion})
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "image artifact identity could not be compared", Fields: []diagnostic.Field{{Label: "hash", Value: image.Hash}, {Label: "side", Value: "saved image"}}, Cause: err}
	}
	if string(left) != string(right) {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image hash conflicts with different artifact metadata", Fields: []diagnostic.Field{{Label: "hash", Value: image.Hash}}, Hint: "preserve the existing artifact and inspect the import or build metadata"}
	}
	return nil
}

// PruneImageArtifacts removes unreferenced leaf artifacts, then repeats so an
// ancestor is removed after its last child. The returned records remain the
// authoritative list of filesystem artifacts that the image service may
// safely delete.
func (s *Store) PruneImageArtifacts(ctx context.Context) ([]domain.Image, error) {
	var removed []domain.Image
	err := s.write(ctx, "prune image artifact state", func(conn *sql.Conn) error {
		for {
			artifacts, err := listImageArtifacts(ctx, conn)
			if err != nil {
				return err
			}
			var leaves []domain.Image
			for _, artifact := range artifacts {
				var referenced int
				if err := conn.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM image_versions WHERE artifact_hash = ?
UNION ALL SELECT 1 FROM image_artifacts WHERE parent_hash = ?
)`, artifact.Hash, artifact.Hash).Scan(&referenced); err != nil {
					return fmt.Errorf("inspect image artifact %q references: %w", artifact.Hash, err)
				}
				if referenced == 0 {
					leaves = append(leaves, artifact)
				}
			}
			if len(leaves) == 0 {
				return nil
			}
			for _, artifact := range leaves {
				if _, err := conn.ExecContext(ctx, `DELETE FROM image_artifacts WHERE hash = ?`, artifact.Hash); err != nil {
					return fmt.Errorf("remove image artifact %q: %w", artifact.Hash, err)
				}
				removed = append(removed, artifact)
			}
		}
	})
	return removed, err
}

func imageIDs(images []domain.Image) []any {
	ids := make([]any, len(images))
	for index := range images {
		ids[index] = images[index].ID
	}
	return ids
}
