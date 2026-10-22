// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package bootmedia adapts the kernel and initramfs in a BFB to the managed
// ARM64 virtual platform. It does not execute BlueField firmware or authenticate
// the BFB. All storage stays in the device's filesystem capability.
package bootmedia

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/pe"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"

	filebackend "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/fat32"
	"github.com/diskfs/go-diskfs/partition/gpt"
	"github.com/nvidia-dev/vmctl/devices/rshim/bootstream"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/ulikunitz/xz/lzma"
)

const (
	MiB       = int64(1 << 20)
	MaxBFB    = 2 * 1024 * MiB
	MaxKernel = 128 * MiB
	MaxImages = 256
	// The BFB's physical earlycon address is not the virtual platform's UART.
	CommandLine = `console=ttyAMA0 earlycon=pl011,0x9000000 initrd=\INITRD`
)

// Build with `just build-rshim-assets` before compiling this device.
//
//go:embed loader/build/bootaa64.efi
var loader []byte

func failure(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}
func invalid(condition string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "RShim BFB cannot boot on the virtual platform", Fields: []diagnostic.Field{{Label: "condition", Value: condition}}}
}
func closeResource(c io.Closer) error {
	if err := c.Close(); err != nil {
		return failure("RShim boot media resource cannot be closed", err)
	}
	return nil
}
func remove(fs device.FileSystem, name string) error {
	if err := fs.Remove(name); err != nil {
		return failure("RShim boot staging file cannot be removed", err)
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	source io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}

// Build requires exclusive ownership of source until it returns. Output is
// created exclusively and removed on failure. The caller owns successful
// output and must remove it after managed BootMedia has taken its own copy.
func Build(ctx context.Context, fs device.FileSystem, source io.ReaderAt, size int64, output string) (media device.BootMedia, result error) {
	images, config, err := bootstream.IndexBoot(ctx, source, size, bootstream.Limits{Bytes: MaxBFB, Images: MaxImages})
	if err != nil {
		return media, err
	}
	kernelImage, initrdImage, err := selectImages(images)
	if err != nil {
		return media, err
	}
	configData := configArchive(config, initrdImage.Size)
	compressed := io.NewSectionReader(source, kernelImage.Offset, kernelImage.Size)
	kernelReader, err := (lzma.ReaderConfig{DictCap: 64 << 20}).NewReader(compressed)
	if err != nil {
		return media, failure("RShim BFB kernel compression is unsupported", err)
	}
	kernel, err := fs.OpenFile(output+".kernel", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return media, failure("RShim kernel staging file cannot be created", err)
	}
	defer func() { result = errors.Join(result, closeResource(kernel), remove(fs, output+".kernel")) }()
	decoded, err := io.CopyBuffer(kernel, contextReader{ctx, io.LimitReader(kernelReader, MaxKernel+1)}, make([]byte, 64<<10))
	if err != nil {
		return media, failure("RShim BFB kernel cannot be decoded", err)
	}
	if decoded == 0 || decoded > MaxKernel {
		return media, invalid("decoded kernel must be between 1 byte and 128 MiB")
	}
	if err := validateEFI(kernel); err != nil {
		return media, err
	}
	var magic [2]byte
	if _, err := source.ReadAt(magic[:], initrdImage.Offset); err != nil {
		return media, failure("RShim initramfs cannot be read", err)
	}
	if magic != [2]byte{0x1f, 0x8b} {
		return media, invalid("initramfs must use gzip compression")
	}
	if _, err := kernel.Seek(0, io.SeekStart); err != nil {
		return media, failure("RShim decoded kernel cannot be rewound", err)
	}
	out, err := fs.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return media, failure("RShim boot media cannot be created", err)
	}
	defer func() {
		result = errors.Join(result, closeResource(out))
		if result != nil {
			result = errors.Join(result, remove(fs, output))
		}
	}()
	// FAT overhead, directories and alignment are bounded independently of
	// the compressed input. Individual files remain below FAT's 4 GiB limit.
	espSize := max(64*MiB, (decoded+initrdImage.Size+int64(len(configData))+64*MiB+MiB-1)/MiB*MiB)
	media.SizeBytes = espSize + 2*MiB
	if err := out.Truncate(media.SizeBytes); err != nil {
		return media, failure("RShim boot media cannot be sized", err)
	}
	table := &gpt.Table{LogicalSectorSize: 512, PhysicalSectorSize: 512, ProtectiveMBR: true,
		Partitions: []*gpt.Partition{{Index: 1, Start: 2048, End: 2048 + uint64(espSize/512) - 1, Type: gpt.EFISystemPartition, Name: "RShim boot"}}}
	if err := table.Write(out, media.SizeBytes); err != nil {
		return media, failure("RShim boot partition table cannot be written", err)
	}
	fat, err := fat32.Create(filebackend.New(out, false), espSize, MiB, 512, "RSHIMBOOT", true)
	if err != nil {
		return media, failure("RShim boot filesystem cannot be created", err)
	}
	if err := fat.Mkdir("/EFI/BOOT"); err != nil {
		return media, failure("RShim EFI directory cannot be created", err)
	}
	for _, entry := range []struct {
		path string
		data io.Reader
	}{
		{"/EFI/BOOT/BOOTAA64.EFI", bytes.NewReader(loader)},
		{"/CMDLINE", bytes.NewBufferString(CommandLine)},
		{"/LINUX.EFI", kernel},
		{"/INITRD", io.MultiReader(io.NewSectionReader(source, initrdImage.Offset, initrdImage.Size), bytes.NewReader(configData))},
	} {
		if err := writeFile(ctx, fat, entry.path, entry.data); err != nil {
			return media, err
		}
	}
	if err := out.Sync(); err != nil {
		return media, failure("RShim boot media cannot be synchronized", err)
	}
	digest := sha256.New()
	if _, err := io.CopyBuffer(digest, contextReader{ctx, io.NewSectionReader(out, 0, media.SizeBytes)}, make([]byte, 64<<10)); err != nil {
		return media, failure("RShim boot media cannot be hashed", err)
	}
	media.SHA256 = fmt.Sprintf("%x", digest.Sum(nil))
	return media, nil
}

func selectImages(images []bootstream.Image) (kernel, initrd bootstream.Image, err error) {
	for _, image := range images {
		switch image.ID {
		case 62:
			if kernel.Size != 0 || image.Version != 0 || image.Size == 0 {
				return kernel, initrd, invalid("kernel image must be unique, nonempty, and version 0")
			}
			kernel = image
		case 63:
			if initrd.Size != 0 || image.Version != 0 || image.Size < 10 {
				return kernel, initrd, invalid("initramfs image must be unique, gzip-sized, and version 0")
			}
			initrd = image
		}
	}
	if kernel.Size == 0 || initrd.Size == 0 {
		return kernel, initrd, invalid("kernel image 62 and initramfs image 63 are required")
	}
	return kernel, initrd, nil
}

func validateEFI(source io.ReaderAt) (result error) {
	image, err := pe.NewFile(source)
	if err != nil {
		return failure("RShim decoded kernel is not an EFI image", err)
	}
	defer func() { result = errors.Join(result, closeResource(image)) }()
	header, ok := image.OptionalHeader.(*pe.OptionalHeader64)
	if image.Machine != pe.IMAGE_FILE_MACHINE_ARM64 || !ok || header.Subsystem != pe.IMAGE_SUBSYSTEM_EFI_APPLICATION {
		return invalid("kernel must be an ARM64 EFI application")
	}
	return nil
}

func writeFile(ctx context.Context, fs *fat32.FileSystem, path string, source io.Reader) (result error) {
	file, err := fs.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR)
	if err != nil {
		return failure("RShim boot file cannot be created", err)
	}
	defer func() { result = errors.Join(result, closeResource(file)) }()
	// The FAT library updates allocation tables and traverses the existing
	// cluster chain on every Write. Small writes make a production initramfs
	// spend minutes rewriting metadata. Bound memory while batching growth.
	buffered := bufio.NewWriterSize(file, 8<<20)
	if _, err := io.CopyBuffer(buffered, contextReader{ctx, source}, make([]byte, 64<<10)); err != nil {
		return failure("RShim boot file cannot be written", err)
	}
	if err := ctx.Err(); err != nil {
		return failure("RShim boot file cannot be written", err)
	}
	if err := buffered.Flush(); err != nil {
		return failure("RShim boot file cannot be written", err)
	}
	return nil
}
