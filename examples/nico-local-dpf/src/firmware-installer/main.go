// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// firmware-installer models the narrow firmware operation that generic QEMU
// does not provide: consuming a DPF-selected BFB from read-only provisioning
// media and installing it on the DPU target disk.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	provisioningMagic   = "NICO-DPF-PROVISION/1"
	bfbURLPrefix        = "BFB-URL: "
	dpfBFBRegistry      = "192.168.50.250:30085"
	dpfHeader           = `cat << \EOF > /mnt/etc/cloud/cloud.cfg.d/dpf.cfg`
	userHeader          = `cat << \EOF > /mnt/var/lib/cloud/seed/nocloud-net/user-data`
	maxMediaBytes       = 128 * 1024
	imageCommandTimeout = 5 * time.Minute
)

type configuration struct {
	mediaDevice string
	targetDisk  string
	wait        time.Duration
	poll        time.Duration
}

type provisionRequest struct {
	requestID string
	bfbURL    string
	bfCfg     []byte
}

type commandRunner func(context.Context, string, ...string) error

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	cfg := configuration{
		mediaDevice: os.Getenv("NICO_DPF_PROVISIONING_MEDIA_DEVICE"),
		targetDisk:  valueOrDefault(os.Getenv("NICO_DPF_TARGET_DISK"), "/dev/vda"),
		wait:        0,
		poll:        2 * time.Second,
	}
	if err := run(ctx, cfg, nil); err != nil {
		log.Printf("DPU firmware installation failed: %v", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg configuration, runner commandRunner) error {
	if cfg.wait < 0 || cfg.poll <= 0 {
		return errors.New("provisioning media wait must not be negative and poll duration must be positive")
	}
	if cfg.targetDisk == "" {
		return errors.New("DPU target disk is required")
	}
	request, device, err := waitForProvisionRequest(ctx, cfg)
	if err != nil {
		return err
	}
	log.Printf("consuming DPF provisioning request from %s", device)
	if runner == nil {
		runner = executeCommand
	}
	if err := validateTarget(cfg.targetDisk, device); err != nil {
		return err
	}
	return install(ctx, cfg.targetDisk, request, runner)
}

func waitForProvisionRequest(ctx context.Context, cfg configuration) (provisionRequest, string, error) {
	var timeout <-chan time.Time
	var timer *time.Timer
	if cfg.wait > 0 {
		timer = time.NewTimer(cfg.wait)
		timeout = timer.C
		defer timer.Stop()
	}
	ticker := time.NewTicker(cfg.poll)
	defer ticker.Stop()
	for {
		request, device, found, err := findProvisionRequest(cfg.mediaDevice)
		if err != nil {
			return provisionRequest{}, "", err
		}
		if found {
			return request, device, nil
		}
		select {
		case <-ctx.Done():
			return provisionRequest{}, "", fmt.Errorf("wait for DPF provisioning media: %w", ctx.Err())
		case <-timeout:
			return provisionRequest{}, "", errors.New("DPF provisioning media did not appear within the firmware installation window")
		case <-ticker.C:
		}
	}
}

func findProvisionRequest(configured string) (provisionRequest, string, bool, error) {
	devices, err := mediaDevices(configured)
	if err != nil {
		return provisionRequest{}, "", false, err
	}
	var found provisionRequest
	var foundDevice string
	for _, device := range devices {
		request, matches, err := readProvisionRequest(device)
		if err != nil {
			return provisionRequest{}, "", false, err
		}
		if !matches {
			continue
		}
		if foundDevice != "" {
			return provisionRequest{}, "", false, errors.New("more than one DPF provisioning medium is attached")
		}
		found = request
		foundDevice = device
	}
	return found, foundDevice, foundDevice != "", nil
}

func readProvisionRequest(device string) (provisionRequest, bool, error) {
	media, found, err := installermedia.ReadRequest(device)
	if err != nil {
		return provisionRequest{}, found, err
	}
	if found {
		// Reuse the existing installation contract checks; do not execute bf.cfg.
		raw := []byte(provisioningMagic + "\n" + bfbURLPrefix + media.BFBURL + "\n\n" + media.BFCfg)
		request, err := parseProvisionRequest(raw)
		if err != nil {
			return provisionRequest{}, true, err
		}
		request.requestID = media.ID
		return request, true, nil
	}
	raw, err := readMedium(device)
	if err != nil {
		return provisionRequest{}, false, err
	}
	if !bytes.HasPrefix(raw, []byte(provisioningMagic+"\n")) {
		return provisionRequest{}, false, nil
	}
	request, err := parseProvisionRequest(raw)
	return request, true, err
}

func mediaDevices(configured string) ([]string, error) {
	if configured != "" {
		info, err := os.Stat(configured)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, fmt.Errorf("inspect configured provisioning medium: %w", err)
		}
		if info.Mode()&os.ModeDevice == 0 && !info.Mode().IsRegular() {
			return nil, errors.New("configured provisioning medium is not a block device or regular file")
		}
		return []string{configured}, nil
	}
	blocks, err := filepath.Glob("/sys/class/block/vd*")
	if err != nil {
		return nil, fmt.Errorf("enumerate provisioning media: %w", err)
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

func readMedium(device string) (result []byte, returnErr error) {
	medium, err := os.Open(device)
	if err != nil {
		return nil, fmt.Errorf("open provisioning medium %s: %w", device, err)
	}
	defer func() {
		if err := medium.Close(); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close provisioning medium %s: %w", device, err))
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(medium, maxMediaBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read provisioning medium %s: %w", device, err)
	}
	raw = bytes.TrimRight(raw, "\x00")
	if len(raw) > maxMediaBytes {
		return nil, fmt.Errorf("provisioning medium %s exceeds %d bytes", device, maxMediaBytes)
	}
	return raw, nil
}

func parseProvisionRequest(raw []byte) (provisionRequest, error) {
	if bytes.IndexByte(raw, 0) >= 0 {
		return provisionRequest{}, errors.New("payload contains an embedded NUL")
	}
	lines := bytes.SplitN(raw, []byte("\n"), 4)
	if len(lines) != 4 || string(lines[0]) != provisioningMagic ||
		!bytes.HasPrefix(lines[1], []byte(bfbURLPrefix)) || len(lines[1]) == len(bfbURLPrefix) ||
		len(lines[2]) != 0 {
		return provisionRequest{}, errors.New("payload header is malformed")
	}
	bfbURL := string(bytes.TrimPrefix(lines[1], []byte(bfbURLPrefix)))
	if err := validateBFBURL(bfbURL); err != nil {
		return provisionRequest{}, err
	}
	bfCfg := lines[3]
	if len(bfCfg) == 0 || !bytes.Contains(bfCfg, []byte(dpfHeader+"\n")) ||
		!bytes.Contains(bfCfg, []byte(userHeader+"\n")) {
		return provisionRequest{}, errors.New("payload does not contain the required DPF bf.cfg heredocs")
	}
	return provisionRequest{bfbURL: bfbURL, bfCfg: append([]byte(nil), bfCfg...)}, nil
}

func validateBFBURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("parse BFB URL: %w", err)
	}
	if parsed.Scheme != "http" || parsed.Host != dpfBFBRegistry || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || !strings.HasPrefix(parsed.Path, "/bfb/") {
		return errors.New("BFB URL is outside the DPF BFB registry")
	}
	path := strings.TrimPrefix(parsed.Path, "/bfb/")
	if !safeRelativePath(path) || strings.Contains(path, "/") || !strings.HasSuffix(path, ".bfb") {
		return errors.New("BFB URL has an invalid image path")
	}
	return nil
}

func safeRelativePath(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	for _, character := range path {
		if character > 127 || !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || strings.ContainsRune("._-/", character)) {
			return false
		}
	}
	return true
}

func install(ctx context.Context, target string, request provisionRequest, runner commandRunner) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("start DPF-selected BFB installation: %w", err)
	}
	if request.requestID == "" {
		return errors.New("installation requires identified bootable media")
	}
	completed, err := installermedia.Installed(target, request.requestID)
	if err != nil {
		var pathErr *os.PathError
		if !errors.Is(err, installermedia.ErrIncompleteInstallation) || errors.As(err, &pathErr) || errors.Is(err, syscall.EIO) {
			return err
		}
		log.Printf("warning: cannot verify previous installation; rewriting the requested BFB: %v", err)
	}
	if completed {
		log.Printf("installation request %s already completed; returning to normal boot", request.requestID)
		return runner(ctx, "systemctl", "reboot")
	}
	for attempt := 1; attempt <= 3; attempt++ {
		log.Printf("streaming DPF-selected BFB %s to %s (attempt %d/3)", request.bfbURL, target, attempt)
		// Keep one reader in the old installer QEMU's HTTP backend. Parallel
		// completions can strand I/O (upstream QEMU fix 6f7b0a23a6ea). This is a
		// transport workaround, not a different image or boot-selection path.
		convertErr := runImageCommand(ctx, runner, "convert", "-p", "-m", "1", "-f", "qcow2", "-O", "raw", "-S", "0", request.bfbURL, target)
		if convertErr == nil {
			if err := runner(ctx, "sync"); err != nil {
				return err
			}
			log.Printf("verifying DPF-selected BFB on %s (attempt %d/3)", target, attempt)
			compareErr := runImageCommand(ctx, runner, "compare", "-f", "qcow2", "-F", "raw", request.bfbURL, target)
			if compareErr == nil {
				for _, command := range []struct {
					name string
					args []string
				}{
					{name: "sgdisk", args: []string{"-epv", target}},
					{name: "partprobe", args: []string{target}},
					{name: "sync"},
					{name: "blockdev", args: []string{"--flushbufs", target}},
				} {
					if err := runner(ctx, command.name, command.args...); err != nil {
						return err
					}
				}
				if err := installermedia.MarkInstalled(target, request.requestID); err != nil {
					return err
				}
				return runner(ctx, "systemctl", "reboot")
			}
			convertErr = compareErr
		}
		if ctx.Err() != nil {
			return fmt.Errorf("DPF-selected BFB installation canceled: %w", errors.Join(ctx.Err(), convertErr))
		}
		if attempt == 3 {
			return fmt.Errorf("install and verify DPF-selected BFB after 3 attempts: %w", convertErr)
		}
		log.Printf("warning: BFB installation attempt %d/3 failed; retrying in %s: %v", attempt, time.Duration(attempt*5)*time.Second, convertErr)
		delay := time.NewTimer(time.Duration(attempt*5) * time.Second)
		select {
		case <-ctx.Done():
			delay.Stop()
			return fmt.Errorf("retry DPF-selected BFB installation: %w", ctx.Err())
		case <-delay.C:
		}
	}
	return errors.New("unreachable DPF firmware installation state")
}

// Bound the whole subprocess, not just individual HTTP requests: a curl
// completion-loop stall can outlive curl's own transfer timeout. Run must reap
// the canceled child before returning so two attempts never write concurrently.
func runImageCommand(ctx context.Context, runner commandRunner, operation string, arguments ...string) error {
	commandCtx, cancel := context.WithTimeout(ctx, imageCommandTimeout)
	defer cancel()
	err := runner(commandCtx, "qemu-img", append([]string{operation}, arguments...)...)
	if commandCtx.Err() != nil {
		code, summary := diagnostic.CodeUnavailable, "BFB image operation canceled"
		if errors.Is(commandCtx.Err(), context.DeadlineExceeded) {
			code, summary = diagnostic.CodeTimeout, "BFB image operation timed out"
		}
		return &diagnostic.Error{
			Code: code, Summary: summary,
			Fields: []diagnostic.Field{{Label: "operation", Value: operation}, {Label: "time limit", Value: imageCommandTimeout.String()}},
			Cause:  errors.Join(commandCtx.Err(), err),
		}
	}
	return err
}

func executeCommand(ctx context.Context, name string, arguments ...string) error {
	command := exec.CommandContext(ctx, name, arguments...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "Installer command failed",
			Fields: []diagnostic.Field{{Label: "command", Value: name}},
			Cause:  errors.Join(ctx.Err(), err),
		}
	}
	return nil
}

func valueOrDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
