package imageartifact

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/domain"
)

const (
	Schema          = "vm.image/v1"
	IdentityVersion = 2
	manifestName    = "manifest.json"
	maxManifestSize = 1 << 20
	maxDiskSize     = int64(16 << 40) // 16 TiB
)

type Source struct {
	Name      string    `json:"name"`
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"createdAt"`
}

type Disk struct {
	Name          string `json:"name"`
	Format        string `json:"format"`
	SizeBytes     int64  `json:"sizeBytes"`
	ContentDigest string `json:"contentDigest"`
}

type Hardware struct {
	Arch            string `json:"arch"`
	CPUs            int    `json:"cpus"`
	MemoryMiB       int    `json:"memoryMiB"`
	BootOnceNetwork bool   `json:"bootOnceNetwork"`
}

type ProfileSource struct {
	Suite            string `json:"suite"`
	Name             string `json:"name"`
	Protocol         int    `json:"protocol"`
	DefinitionDigest string `json:"definitionDigest"`
	BuildDigest      string `json:"buildDigest"`
}

type Manifest struct {
	Schema          string                    `json:"schema"`
	IdentityVersion int                       `json:"identityVersion"`
	Hash            string                    `json:"hash"`
	Source          Source                    `json:"source"`
	Disk            Disk                      `json:"disk"`
	Hardware        Hardware                  `json:"hardware"`
	SSHUser         string                    `json:"sshUser,omitempty"`
	Probes          *domain.ProbeRegistration `json:"probes,omitempty"`
	Profile         *ProfileSource            `json:"profile,omitempty"`
}

type identity struct {
	Version         int                       `json:"version"`
	ContentDigest   string                    `json:"contentDigest"`
	Format          string                    `json:"format"`
	Arch            string                    `json:"arch"`
	CPUs            int                       `json:"cpus"`
	MemoryMiB       int                       `json:"memoryMiB"`
	BootOnceNetwork bool                      `json:"bootOnceNetwork"`
	SSHUser         string                    `json:"sshUser,omitempty"`
	Probes          *domain.ProbeRegistration `json:"probes,omitempty"`
}

func Hash(image domain.Image) (string, error) {
	encoded, err := json.Marshal(identity{
		Version: IdentityVersion, ContentDigest: image.ContentDigest,
		Format: image.Format, Arch: image.Arch, CPUs: image.CPUs,
		MemoryMiB: image.MemoryMiB, BootOnceNetwork: image.BootOnceNetwork,
		SSHUser: image.SSHUser, Probes: image.Probes,
	})
	if err != nil {
		return "", fmt.Errorf("encode image identity: %w", err)
	}
	digest := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func Write(output io.Writer, image domain.Image) error {
	file, err := os.Open(image.DiskPath)
	if err != nil {
		return fmt.Errorf("open image disk: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect image disk: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("image disk is not a regular file")
	}
	diskName := "disk." + safeFormat(image.Format)
	manifest := Manifest{
		Schema: Schema, IdentityVersion: image.IdentityVersion, Hash: image.Hash,
		Source:   Source{Name: image.Tag, Version: image.Version, CreatedAt: image.CreatedAt.UTC()},
		Disk:     Disk{Name: diskName, Format: image.Format, SizeBytes: image.SizeBytes, ContentDigest: image.ContentDigest},
		Hardware: Hardware{Arch: image.Arch, CPUs: image.CPUs, MemoryMiB: image.MemoryMiB, BootOnceNetwork: image.BootOnceNetwork},
		SSHUser:  image.SSHUser, Probes: image.Probes,
	}
	if image.ProfileSuite != "" {
		manifest.Profile = &ProfileSource{Suite: image.ProfileSuite, Name: image.ProfileName,
			Protocol: image.ProfileProtocol, DefinitionDigest: image.ProfileDefinitionDigest,
			BuildDigest: image.ProfileBuildDigest}
	}
	if manifest.IdentityVersion == 0 {
		manifest.IdentityVersion = 1
	}
	if err := validateManifest(manifest); err != nil {
		return err
	}
	if manifest.IdentityVersion == IdentityVersion {
		calculated, err := Hash(image)
		if err != nil {
			return err
		}
		if calculated != manifest.Hash {
			return fmt.Errorf("image identity hash is %s; expected %s", calculated, manifest.Hash)
		}
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode image manifest: %w", err)
	}
	if len(encoded) > maxManifestSize {
		return fmt.Errorf("image manifest exceeds %d bytes", maxManifestSize)
	}
	gz := gzip.NewWriter(output)
	gz.Header.ModTime = time.Time{}
	gz.Header.OS = 255
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o600, Size: int64(len(encoded)), ModTime: time.Unix(0, 0), Format: tar.FormatPAX}); err != nil {
		return fmt.Errorf("write image manifest header: %w", err)
	}
	if _, err := tw.Write(encoded); err != nil {
		return fmt.Errorf("write image manifest: %w", err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: diskName, Mode: 0o600, Size: info.Size(), ModTime: time.Unix(0, 0), Format: tar.FormatPAX}); err != nil {
		return fmt.Errorf("write image disk header: %w", err)
	}
	if _, err := io.Copy(tw, file); err != nil {
		return fmt.Errorf("write image disk: %w", err)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("finish image archive: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("finish compressed image archive: %w", err)
	}
	return nil
}

func Read(input io.Reader, diskPath string) (domain.Image, Source, error) {
	buffered := bufio.NewReader(input)
	gz, err := gzip.NewReader(buffered)
	if err != nil {
		return domain.Image{}, Source{}, fmt.Errorf("open compressed image archive: %w", err)
	}
	gz.Multistream(false)
	defer gz.Close()
	tw := tar.NewReader(gz)
	header, err := tw.Next()
	if err != nil {
		return domain.Image{}, Source{}, fmt.Errorf("read image manifest header: %w", err)
	}
	if header.Name != manifestName || !header.FileInfo().Mode().IsRegular() || header.Size < 1 || header.Size > maxManifestSize {
		return domain.Image{}, Source{}, fmt.Errorf("image archive must begin with a bounded regular %s", manifestName)
	}
	data, err := io.ReadAll(io.LimitReader(tw, maxManifestSize+1))
	if err != nil {
		return domain.Image{}, Source{}, fmt.Errorf("read image manifest: %w", err)
	}
	var manifest Manifest
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return domain.Image{}, Source{}, fmt.Errorf("decode image manifest: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return domain.Image{}, Source{}, fmt.Errorf("decode image manifest: trailing JSON value")
	}
	if err := validateManifest(manifest); err != nil {
		return domain.Image{}, Source{}, err
	}
	header, err = tw.Next()
	if err != nil {
		return domain.Image{}, Source{}, fmt.Errorf("read image disk header: %w", err)
	}
	if header.Name != manifest.Disk.Name || !header.FileInfo().Mode().IsRegular() || header.Size != manifest.Disk.SizeBytes {
		return domain.Image{}, Source{}, fmt.Errorf("image disk entry does not match its manifest")
	}
	destination, err := os.OpenFile(diskPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return domain.Image{}, Source{}, fmt.Errorf("create imported image disk: %w", err)
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(destination, hasher), tw)
	if copyErr == nil {
		copyErr = destination.Sync()
	}
	if closeErr := destination.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return domain.Image{}, Source{}, fmt.Errorf("write imported image disk: %w", copyErr)
	}
	if written != manifest.Disk.SizeBytes {
		return domain.Image{}, Source{}, fmt.Errorf("imported image disk size is %d; expected %d", written, manifest.Disk.SizeBytes)
	}
	digest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if digest != manifest.Disk.ContentDigest {
		return domain.Image{}, Source{}, fmt.Errorf("imported image disk digest is %s; expected %s", digest, manifest.Disk.ContentDigest)
	}
	if extra, nextErr := tw.Next(); nextErr != io.EOF {
		if nextErr != nil {
			return domain.Image{}, Source{}, fmt.Errorf("finish image archive: %w", nextErr)
		}
		return domain.Image{}, Source{}, fmt.Errorf("image archive contains unexpected entry %q", extra.Name)
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return domain.Image{}, Source{}, fmt.Errorf("finish compressed image archive: %w", err)
	}
	if err := gz.Close(); err != nil {
		return domain.Image{}, Source{}, fmt.Errorf("close compressed image archive: %w", err)
	}
	if _, err := buffered.ReadByte(); err != io.EOF {
		if err != nil {
			return domain.Image{}, Source{}, fmt.Errorf("inspect image archive trailer: %w", err)
		}
		return domain.Image{}, Source{}, fmt.Errorf("image archive contains trailing data")
	}
	image := domain.Image{
		Hash: manifest.Hash, DiskPath: diskPath, Format: manifest.Disk.Format,
		Arch: manifest.Hardware.Arch, CPUs: manifest.Hardware.CPUs,
		MemoryMiB: manifest.Hardware.MemoryMiB, BootOnceNetwork: manifest.Hardware.BootOnceNetwork,
		SSHUser: manifest.SSHUser, Probes: manifest.Probes, SizeBytes: written,
		ContentDigest: digest, Managed: true, IdentityVersion: manifest.IdentityVersion,
	}
	if manifest.Profile != nil {
		image.ProfileSuite, image.ProfileName = manifest.Profile.Suite, manifest.Profile.Name
		image.ProfileProtocol = manifest.Profile.Protocol
		image.ProfileDefinitionDigest, image.ProfileBuildDigest = manifest.Profile.DefinitionDigest, manifest.Profile.BuildDigest
	}
	if manifest.IdentityVersion == IdentityVersion {
		calculated, hashErr := Hash(image)
		if hashErr != nil {
			return domain.Image{}, Source{}, hashErr
		}
		if calculated != manifest.Hash {
			return domain.Image{}, Source{}, fmt.Errorf("image identity hash is %s; expected %s", calculated, manifest.Hash)
		}
	}
	return image, manifest.Source, nil
}

func validateManifest(manifest Manifest) error {
	if manifest.Schema != Schema {
		return fmt.Errorf("unsupported image artifact schema %q", manifest.Schema)
	}
	if manifest.IdentityVersion != 1 && manifest.IdentityVersion != IdentityVersion {
		return fmt.Errorf("unsupported image identity version %d", manifest.IdentityVersion)
	}
	if !validDigest(manifest.Hash) || !validDigest(manifest.Disk.ContentDigest) {
		return fmt.Errorf("image manifest contains an invalid SHA-256 digest")
	}
	if manifest.Source.Name == "" || manifest.Source.Version < 1 || manifest.Source.CreatedAt.IsZero() {
		return fmt.Errorf("image manifest contains invalid source provenance")
	}
	if manifest.Disk.Name != "disk."+safeFormat(manifest.Disk.Format) || manifest.Disk.SizeBytes < 0 || manifest.Disk.SizeBytes > maxDiskSize {
		return fmt.Errorf("image manifest contains an invalid disk description")
	}
	if manifest.Hardware.Arch == "" || manifest.Hardware.CPUs < 0 || manifest.Hardware.MemoryMiB < 0 {
		return fmt.Errorf("image manifest contains invalid hardware defaults")
	}
	if manifest.Profile != nil && (manifest.Profile.Suite == "" || manifest.Profile.Name == "" || manifest.Profile.Protocol < 1 || !validDigest(manifest.Profile.DefinitionDigest) || !validDigest(manifest.Profile.BuildDigest)) {
		return fmt.Errorf("image manifest contains invalid profile provenance")
	}
	return nil
}

func safeFormat(format string) string {
	format = strings.TrimPrefix(strings.ToLower(format), ".")
	if format == "" || strings.ContainsAny(format, `/\\`) {
		return "disk"
	}
	return format
}

func validDigest(value string) bool {
	raw := strings.TrimPrefix(value, "sha256:")
	if len(raw) != sha256.Size*2 || raw == value {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}
