// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	dpfHeader  = `cat << \EOF > /mnt/etc/cloud/cloud.cfg.d/dpf.cfg`
	userHeader = `cat << \EOF > /mnt/var/lib/cloud/seed/nocloud-net/user-data`
	datasource = "datasource:\n  NoCloud:\n    fs_label: null\n"
)

var (
	errNoDPFMedia = errors.New("medium does not contain DPF configuration")
	instanceID    = regexp.MustCompile(`^instance-id: nico-local-dpf-[0-9a-f]{64}\n$`)
)

type config struct {
	mediaRoot   string
	mediaDevice string
	runtimeRoot string
	targetRoot  string
	cloudInit   string
}

type payload struct {
	dpf       []byte
	metadata  []byte
	userdata  []byte
	checksums []byte
}

func main() {
	if err := run(config{
		mediaRoot:   os.Getenv("NICO_DPF_MEDIA_ROOT"),
		mediaDevice: os.Getenv("NICO_DPF_MEDIA_DEVICE"),
		runtimeRoot: valueOrDefault(os.Getenv("NICO_DPF_RUNTIME_ROOT"), "/run"),
		targetRoot:  os.Getenv("NICO_DPF_TARGET_ROOT"),
		cloudInit:   valueOrDefault(os.Getenv("NICO_DPF_CLOUD_INIT_BIN"), "cloud-init"),
	}, nil); err != nil {
		fmt.Fprintf(os.Stderr, "DPU firmware media is invalid\n  reason: %v\n", err)
		os.Exit(1)
	}
}

func run(cfg config, cleanCloudInit func() error) error {
	media, found, err := loadPayload(cfg)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if err := validatePayload(media); err != nil {
		return err
	}
	if cleanCloudInit == nil {
		cleanCloudInit = func() error {
			command := exec.Command(cfg.cloudInit, "clean", "--logs")
			if output, err := command.CombinedOutput(); err != nil {
				return fmt.Errorf("reset cloud-init: %w: %s", err, strings.TrimSpace(string(output)))
			}
			return nil
		}
	}
	return installPayload(cfg.targetRoot, media, cleanCloudInit)
}

func valueOrDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func loadPayload(cfg config) (payload, bool, error) {
	if cfg.mediaRoot != "" {
		media, err := readPayloadDirectory(cfg.mediaRoot)
		return media, err == nil, err
	}
	devices, err := mediaDevices(cfg.mediaDevice)
	if err != nil {
		return payload{}, false, err
	}
	var matches []payload
	for _, device := range devices {
		media, err := extractBFCfg(device)
		if errors.Is(err, errNoDPFMedia) {
			continue
		}
		if err != nil {
			return payload{}, false, fmt.Errorf("firmware media on %s contains an invalid DPF bf.cfg: %w", device, err)
		}
		matches = append(matches, media)
	}
	if len(matches) == 0 {
		return payload{}, false, nil
	}
	if len(matches) != 1 {
		return payload{}, false, errors.New("more than one DPF firmware medium is attached")
	}
	return matches[0], true, nil
}

func mediaDevices(configured string) ([]string, error) {
	if configured != "" {
		info, err := os.Stat(configured)
		if err != nil {
			return nil, fmt.Errorf("inspect configured firmware media device: %w", err)
		}
		if info.Mode()&os.ModeDevice == 0 && !info.Mode().IsRegular() {
			return nil, errors.New("configured firmware media device is not a block device or regular file")
		}
		return []string{configured}, nil
	}
	blocks, err := filepath.Glob("/sys/class/block/vd*")
	if err != nil {
		return nil, fmt.Errorf("enumerate firmware media devices: %w", err)
	}
	var devices []string
	for _, block := range blocks {
		if _, err := os.Lstat(filepath.Join(block, "partition")); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect block device %s: %w", block, err)
		}
		readOnly, err := os.ReadFile(filepath.Join(block, "ro"))
		if err != nil {
			return nil, fmt.Errorf("read block device mode for %s: %w", block, err)
		}
		if strings.TrimSpace(string(readOnly)) == "1" {
			devices = append(devices, "/dev/"+filepath.Base(block))
		}
	}
	sort.Strings(devices)
	return devices, nil
}

func extractBFCfg(device string) (payload, error) {
	file, err := os.Open(device)
	if err != nil {
		return payload{}, fmt.Errorf("open medium: %w", err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, 131584))
	closeErr := file.Close()
	if readErr != nil || closeErr != nil {
		var result error
		if readErr != nil {
			result = errors.Join(result, fmt.Errorf("read medium: %w", readErr))
		}
		if closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close medium: %w", closeErr))
		}
		return payload{}, result
	}
	raw = bytes.TrimRight(raw, "\x00")
	if len(raw) == 0 || (!bytes.Contains(raw, []byte(dpfHeader)) && !bytes.Contains(raw, []byte(userHeader))) {
		return payload{}, errNoDPFMedia
	}
	if len(raw) > 128*1024 || bytes.IndexByte(raw, 0) >= 0 {
		return payload{}, errors.New("bf.cfg is empty, oversized, or contains an embedded NUL")
	}
	dpf, err := extractHeredoc(raw, dpfHeader)
	if err != nil {
		return payload{}, fmt.Errorf("extract dpf.cfg: %w", err)
	}
	userdata, err := extractHeredoc(raw, userHeader)
	if err != nil {
		return payload{}, fmt.Errorf("extract user-data: %w", err)
	}
	digest := sha256.Sum256(raw)
	metadata := []byte(fmt.Sprintf("instance-id: nico-local-dpf-%x\n", digest))
	return newPayload(dpf, metadata, userdata), nil
}

func extractHeredoc(raw []byte, header string) ([]byte, error) {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), 128*1024)
	var result bytes.Buffer
	found := 0
	capturing := false
	complete := false
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == header:
			found++
			if found > 1 || capturing || complete {
				return nil, errors.New("payload header is duplicated")
			}
			capturing = true
		case capturing && line == "EOF":
			capturing = false
			complete = true
		case capturing:
			result.WriteString(line)
			result.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan payload: %w", err)
	}
	if found != 1 || capturing || !complete {
		return nil, errors.New("payload heredoc is missing or incomplete")
	}
	return result.Bytes(), nil
}

func newPayload(dpf, metadata, userdata []byte) payload {
	checksum := func(data []byte) string {
		digest := sha256.Sum256(data)
		return hex.EncodeToString(digest[:])
	}
	checksums := []byte(fmt.Sprintf("%s  dpf.cfg\n%s  meta-data\n%s  user-data\n",
		checksum(dpf), checksum(metadata), checksum(userdata)))
	return payload{dpf: dpf, metadata: metadata, userdata: userdata, checksums: checksums}
}

func readPayloadDirectory(root string) (payload, error) {
	read := func(name string, limit int64) ([]byte, error) {
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("required file %s is missing: %w", name, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("required file %s is not a regular file", name)
		}
		if info.Size() > limit {
			return nil, fmt.Errorf("%s exceeds %d bytes", name, limit)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		return data, nil
	}
	dpf, err := read("dpf.cfg", 4096)
	if err != nil {
		return payload{}, err
	}
	metadata, err := read("meta-data", 4096)
	if err != nil {
		return payload{}, err
	}
	userdata, err := read("user-data", 1048576)
	if err != nil {
		return payload{}, err
	}
	checksums, err := read("SHA256SUMS", 512)
	if err != nil {
		return payload{}, err
	}
	return payload{dpf: dpf, metadata: metadata, userdata: userdata, checksums: checksums}, nil
}

func validatePayload(media payload) error {
	if string(media.dpf) != "network:\n  config: disabled\n" {
		return errors.New("dpf.cfg contains an unexpected network configuration")
	}
	if !bytes.HasPrefix(media.userdata, []byte("#cloud-config\n")) {
		return errors.New("user-data is not cloud-init YAML")
	}
	if bytes.IndexByte(media.userdata, 0) >= 0 {
		return errors.New("user-data contains a NUL byte")
	}
	if !instanceID.Match(media.metadata) {
		return errors.New("meta-data has an invalid instance ID")
	}
	expected := newPayload(media.dpf, media.metadata, media.userdata).checksums
	if !bytes.Equal(media.checksums, expected) {
		return errors.New("SHA256SUMS is invalid or firmware payload checksum verification failed")
	}
	return nil
}

func installPayload(root string, media payload, cleanCloudInit func() error) error {
	path := func(name string) string {
		if root == "" {
			return name
		}
		return filepath.Join(root, strings.TrimPrefix(name, "/"))
	}
	dpfPath := path("/etc/cloud/cloud.cfg.d/dpf.cfg")
	datasourcePath := path("/etc/cloud/cloud.cfg.d/nico-local-dpf-seed.cfg")
	userdataPath := path("/var/lib/cloud/seed/nocloud-net/user-data")
	metadataPath := path("/var/lib/cloud/seed/nocloud-net/meta-data")
	statePath := path("/var/lib/nico-local/dpf-firmware-media.sha256")
	digest := sha256.Sum256(media.checksums)
	state := []byte(hex.EncodeToString(digest[:]) + "\n")
	files := []struct {
		path string
		data []byte
		mode os.FileMode
	}{
		{dpfPath, media.dpf, 0o644},
		{datasourcePath, []byte(datasource), 0o644},
		{userdataPath, media.userdata, 0o600},
		{metadataPath, media.metadata, 0o600},
		{statePath, state, 0o600},
	}
	current := true
	for _, file := range files {
		if !sameFile(file.path, file.data, file.mode) {
			current = false
			break
		}
	}
	if current {
		return nil
	}
	for _, file := range files[:4] {
		if err := writeAtomic(file.path, file.data, file.mode); err != nil {
			return err
		}
	}
	if err := cleanCloudInit(); err != nil {
		return err
	}
	return writeAtomic(statePath, state, 0o600)
}

func sameFile(path string, expected []byte, mode os.FileMode) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != mode {
		return false
	}
	actual, err := os.ReadFile(path)
	return err == nil && bytes.Equal(actual, expected)
}

func writeAtomic(path string, data []byte, mode os.FileMode) (result error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", directory, err)
	}
	temporary, err := os.CreateTemp(directory, ".nico-dpf-seed-*")
	if err != nil {
		return fmt.Errorf("create temporary seed file: %w", err)
	}
	name := temporary.Name()
	defer func() {
		if temporary != nil {
			result = errors.Join(result, temporary.Close())
		}
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}()
	if err := temporary.Chmod(mode); err != nil {
		return fmt.Errorf("set seed mode: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		return fmt.Errorf("write seed: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync seed: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close seed: %w", err)
	}
	temporary = nil
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	dir, err := os.Open(directory)
	if err != nil {
		return fmt.Errorf("open seed directory: %w", err)
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	return errors.Join(syncErr, closeErr)
}
