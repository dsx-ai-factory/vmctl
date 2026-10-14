// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// host-firmware-installer models the narrow host-firmware behavior missing
// from generic QEMU: installing the host image selected in NICo from NICo's
// real PXE artifact publication onto the bare target disk.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const (
	defaultTargetDisk = "/dev/vda"
	nicoHostDisk      = "/dev/sda"
	zeroBufferBytes   = 16 * 1024 * 1024
)

type configuration struct {
	selection  imageSelection
	targetDisk string
	tempDir    string
	client     *http.Client
}

type imageSelection struct {
	url    string
	sha256 string
}

type commandRunner func(context.Context, string, ...string) error

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	commandLine, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		log.Printf("host firmware installation failed: read NICo imager command line: %v", err)
		os.Exit(1)
	}
	selection, requestedDisk, err := selectionFromCommandLine(string(commandLine))
	if err != nil {
		log.Printf("host firmware installation failed: %v", err)
		os.Exit(1)
	}
	if requestedDisk != nicoHostDisk {
		log.Printf("host firmware installation failed: NICo selected unsupported host image disk %q", requestedDisk)
		os.Exit(1)
	}
	cfg := configuration{
		selection:  selection,
		targetDisk: valueOrDefault(os.Getenv("NICO_LOCAL_HOST_TARGET_DISK"), defaultTargetDisk),
		tempDir:    valueOrDefault(os.Getenv("NICO_LOCAL_HOST_IMAGE_TEMP_DIR"), "/tmp"),
		client:     &http.Client{Timeout: 30 * time.Minute},
	}
	if err := run(ctx, cfg, nil); err != nil {
		log.Printf("host firmware installation failed: %v", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg configuration, runner commandRunner) (returnErr error) {
	if cfg.targetDisk == "" {
		return errors.New("host target disk is required")
	}
	if cfg.client == nil {
		return errors.New("host image HTTP client is required")
	}
	if err := validateSelection(cfg.selection); err != nil {
		return err
	}
	image, err := downloadImage(ctx, cfg.client, cfg.tempDir, cfg.selection)
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(image); err != nil && !errors.Is(err, os.ErrNotExist) {
			returnErr = errors.Join(returnErr, fmt.Errorf("remove staged host image: %w", err))
		}
	}()
	virtualSize, err := qcowVirtualSize(image)
	if err != nil {
		return err
	}
	if err := clearTargetTail(cfg.targetDisk, virtualSize); err != nil {
		return err
	}
	if runner == nil {
		runner = executeCommand
	}
	log.Printf("installing NICo-selected host image %s on %s", cfg.selection.url, cfg.targetDisk)
	for _, command := range []struct {
		name string
		args []string
	}{
		{name: "qemu-img", args: []string{"convert", "-p", "-f", "qcow2", "-O", "raw", "-S", "0", image, cfg.targetDisk}},
		{name: "sync"},
		{name: "qemu-img", args: []string{"compare", "-f", "qcow2", "-F", "raw", image, cfg.targetDisk}},
		{name: "sgdisk", args: []string{"-epv", cfg.targetDisk}},
		{name: "partprobe", args: []string{cfg.targetDisk}},
		{name: "sync"},
		{name: "blockdev", args: []string{"--flushbufs", cfg.targetDisk}},
		{name: "systemctl", args: []string{"reboot"}},
	} {
		if err := runner(ctx, command.name, command.args...); err != nil {
			return fmt.Errorf("install NICo-selected host image with %s: %w", command.name, err)
		}
	}
	return nil
}

func selectionFromCommandLine(commandLine string) (imageSelection, string, error) {
	selection := imageSelection{}
	// NICo's imager permits an omitted image_disk and discovers the boot
	// drive. This hardware model has one installable host disk: the physical
	// /dev/sda contract is backed by virtio /dev/vda, never the config drive.
	imageDisk := nicoHostDisk
	for _, argument := range strings.Fields(commandLine) {
		name, value, ok := strings.Cut(argument, "=")
		if !ok {
			continue
		}
		switch name {
		case "image_url":
			selection.url = value
		case "image_sha":
			selection.sha256 = value
		case "image_disk":
			imageDisk = value
		}
	}
	if imageDisk != nicoHostDisk {
		return imageSelection{}, "", fmt.Errorf("NICo selected unsupported host image disk %q", imageDisk)
	}
	if err := validateSelection(selection); err != nil {
		return imageSelection{}, "", err
	}
	return selection, imageDisk, nil
}

func validateSelection(selection imageSelection) error {
	parsed, err := url.Parse(selection.url)
	if err != nil {
		return fmt.Errorf("parse NICo-selected host image URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || parsed.Fragment != "" {
		return errors.New("NICo-selected host image must be an HTTP or HTTPS URL without credentials or a fragment")
	}
	if !validDigest(selection.sha256) {
		return fmt.Errorf("NICo-selected host image checksum is invalid: %q", selection.sha256)
	}
	return nil
}

func downloadImage(ctx context.Context, client *http.Client, tempDir string, selection imageSelection) (path string, returnErr error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, selection.url, nil)
	if err != nil {
		return "", fmt.Errorf("create host image request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("download NICo host image: %w", err)
	}
	responseOpen := true
	defer func() {
		if responseOpen {
			if err := response.Body.Close(); err != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("close host image response: %w", err))
			}
		}
	}()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download NICo host image: HTTP %s", response.Status)
	}
	file, err := os.CreateTemp(tempDir, "nico-host-image-*.qcow2")
	if err != nil {
		return "", fmt.Errorf("create staged host image: %w", err)
	}
	path = file.Name()
	fileOpen := true
	keep := false
	defer func() {
		if fileOpen {
			if err := file.Close(); err != nil {
				returnErr = errors.Join(returnErr, fmt.Errorf("close staged host image: %w", err))
			}
		}
		if !keep {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				returnErr = errors.Join(returnErr, fmt.Errorf("remove incomplete host image: %w", err))
			}
		}
	}()
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(file, hash), response.Body); err != nil {
		return "", fmt.Errorf("stage NICo host image: %w", err)
	}
	responseOpen = false
	if err := response.Body.Close(); err != nil {
		return "", fmt.Errorf("close host image response: %w", err)
	}
	actual := fmt.Sprintf("%x", hash.Sum(nil))
	if actual != selection.sha256 {
		return "", fmt.Errorf("NICo host image checksum mismatch: expected %s, got %s", selection.sha256, actual)
	}
	if err := file.Sync(); err != nil {
		return "", fmt.Errorf("sync staged host image: %w", err)
	}
	fileOpen = false
	if err := file.Close(); err != nil {
		return "", fmt.Errorf("close staged host image: %w", err)
	}
	keep = true
	return path, nil
}

func qcowVirtualSize(path string) (size uint64, returnErr error) {
	file, err := os.Open(path) // #nosec G304 -- The path is the installer-created staging file whose image checksum was verified before use.
	if err != nil {
		return 0, fmt.Errorf("open staged host image: %w", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close staged host image header: %w", err))
		}
	}()
	header := make([]byte, 32)
	if _, err := io.ReadFull(file, header); err != nil {
		return 0, fmt.Errorf("read staged host image header: %w", err)
	}
	if string(header[:4]) != "QFI\xfb" {
		return 0, errors.New("NICo host image is not qcow2")
	}
	size = binary.BigEndian.Uint64(header[24:32])
	if size == 0 {
		return 0, errors.New("NICo host image has a zero virtual size")
	}
	return size, nil
}

func clearTargetTail(path string, imageSize uint64) (returnErr error) {
	target, err := os.OpenFile(path, os.O_RDWR, 0) // #nosec G304 -- The boot service selects the host target disk; opening that device for writing is the installer operation.
	if err != nil {
		return fmt.Errorf("open host target disk: %w", err)
	}
	defer func() {
		if err := target.Close(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close host target disk: %w", err))
		}
	}()
	targetSize, err := target.Seek(0, io.SeekEnd)
	if err != nil {
		return fmt.Errorf("measure host target disk: %w", err)
	}
	if targetSize < 0 || uint64(targetSize) < imageSize {
		return fmt.Errorf("host target disk is smaller than the NICo image: target %d bytes, image %d bytes", targetSize, imageSize)
	}
	if _, err := target.Seek(int64(imageSize), io.SeekStart); err != nil { // #nosec G115 -- imageSize is at most the nonnegative int64 targetSize checked above.
		return fmt.Errorf("seek to host target tail: %w", err)
	}
	remaining := uint64(targetSize) - imageSize
	zeroes := make([]byte, zeroBufferBytes)
	for remaining > 0 {
		length := uint64(len(zeroes))
		if remaining < length {
			length = remaining
		}
		if _, err := target.Write(zeroes[:length]); err != nil {
			return fmt.Errorf("clear stale host target tail: %w", err)
		}
		remaining -= length
	}
	if err := target.Sync(); err != nil {
		return fmt.Errorf("sync cleared host target tail: %w", err)
	}
	return nil
}

func executeCommand(ctx context.Context, name string, arguments ...string) error {
	command := exec.CommandContext(ctx, name, arguments...) // #nosec G204 -- Callers select fixed installation utilities and pass argument vectors without a shell.
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("run %s: %w", name, err)
	}
	return nil
}

func validDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, character := range value {
		if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f') {
			return false
		}
	}
	return true
}

func valueOrDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
