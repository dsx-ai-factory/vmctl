// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func installerTemplate(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/installer.efi.hex")
	if err != nil {
		t.Fatal(err)
	}
	efi, err := hex.DecodeString(strings.Join(strings.Fields(string(raw)), ""))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	input, template := filepath.Join(root, "installer.efi"), filepath.Join(root, "template.img")
	if err := os.WriteFile(input, efi, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installermedia.CreateTemplate(input, template); err != nil {
		t.Fatal(err)
	}
	return template
}

func TestFindProvisionRequestOnBootableMedium(t *testing.T) {
	template := installerTemplate(t)
	device := filepath.Join(t.TempDir(), "media.img")
	legacy, err := parseProvisionRequest(validPayload())
	if err != nil {
		t.Fatal(err)
	}
	want := installermedia.Request{Version: 1, ID: strings.Repeat("a", 32), BFBURL: legacy.bfbURL, BFCfg: string(legacy.bfCfg)}
	if err := installermedia.Prepare(template, device, want); err != nil {
		t.Fatal(err)
	}
	got, selectedDevice, found, err := findProvisionRequest(device)
	if err != nil || !found || selectedDevice != device || got.requestID != want.ID || got.bfbURL != want.BFBURL || string(got.bfCfg) != want.BFCfg {
		t.Fatalf("bootable provisioning media = %#v, %q, %t, %v", got, selectedDevice, found, err)
	}
}

func validPayload() []byte {
	return []byte(strings.Join([]string{
		provisioningMagic,
		bfbURLPrefix + "http://192.168.50.250:30085/bfb/nico.bfb",
		"",
		dpfHeader,
		"network:",
		"  config: disabled",
		"EOF",
		userHeader,
		"#cloud-config",
		"write_files: []",
		"EOF",
		"",
	}, "\n"))
}

func TestParseProvisionRequest(t *testing.T) {
	t.Parallel()
	request, err := parseProvisionRequest(validPayload())
	if err != nil {
		t.Fatal(err)
	}
	if request.bfbURL != "http://192.168.50.250:30085/bfb/nico.bfb" {
		t.Fatalf("BFB URL = %q", request.bfbURL)
	}
	if !strings.Contains(string(request.bfCfg), userHeader) {
		t.Fatal("bf.cfg was not preserved")
	}
}

func TestParseProvisionRequestRejectsInvalidPayload(t *testing.T) {
	t.Parallel()
	valid := string(validPayload())
	for name, payload := range map[string]string{
		"wrong magic":    strings.Replace(valid, provisioningMagic, "OTHER/1", 1),
		"wrong registry": strings.Replace(valid, dpfBFBRegistry, "evil.test", 1),
		"query":          strings.Replace(valid, "nico.bfb", "nico.bfb?other", 1),
		"nested image":   strings.Replace(valid, "nico.bfb", "nested/nico.bfb", 1),
		"missing config": strings.Replace(valid, userHeader, "other", 1),
		"embedded NUL":   valid + "\x00junk",
	} {
		name, payload := name, payload
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := parseProvisionRequest([]byte(payload)); err == nil {
				t.Fatal("parseProvisionRequest() succeeded; want rejection")
			}
		})
	}
}

func TestFindProvisionRequestIgnoresOtherMedia(t *testing.T) {
	t.Parallel()
	device := filepath.Join(t.TempDir(), "media.raw")
	if err := os.WriteFile(device, []byte("ordinary media\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, found, err := findProvisionRequest(device)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("ordinary medium was selected")
	}
}

func TestInstallUsesRequestedBFBAndReboots(t *testing.T) {
	t.Parallel()
	var commands [][]string
	runner := func(_ context.Context, name string, arguments ...string) error {
		commands = append(commands, append([]string{name}, arguments...))
		return nil
	}
	target := installerTemplate(t)
	request := provisionRequest{requestID: strings.Repeat("b", 32), bfbURL: "http://192.168.50.250:30085/bfb/nico.bfb"}
	writeImage := func(context.Context, string, string) error { return nil }
	if err := installWithImage(context.Background(), target, request, runner, writeImage); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"sgdisk", "-epv", target},
		{"partprobe", target},
		{"sync"},
		{"blockdev", "--flushbufs", target},
		{"systemctl", "reboot"},
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("commands = %#v, want %#v", commands, want)
	}
	commands = nil
	if err := installWithImage(context.Background(), target, request, runner, writeImage); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(commands, [][]string{{"systemctl", "reboot"}}) {
		t.Fatalf("completed installation replayed disk writes: %#v", commands)
	}
}

func TestProgressingImageOutlivesOldDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, progress, stop := progressContext(context.Background())
		defer stop()
		for range 3 {
			time.Sleep(4 * time.Minute)
			progress()
			if ctx.Err() != nil {
				t.Fatal("progressing transfer canceled", context.Cause(ctx))
			}
		}
	})
}

func TestImageStallDiagnostic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, _, stop := progressContext(context.Background())
		defer stop()
		<-ctx.Done()
		err := context.Cause(ctx)
		var detail *diagnostic.Error
		if !errors.As(err, &detail) || detail.Code != diagnostic.CodeTimeout || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stall lost classification or cause: %v", err)
		}
		want := "DPU raw image transfer stalled\n  inactivity limit: 5m0s\n  system error: context deadline exceeded"
		if err.Error() != want {
			t.Fatalf("diagnostic=%q, want %q", err.Error(), want)
		}
	})
}

func TestInstallRetriesStalledRawTransfers(t *testing.T) {
	for _, recover := range []bool{false, true} {
		t.Run(fmt.Sprintf("recover=%t", recover), func(t *testing.T) {
			target := installerTemplate(t)
			request := provisionRequest{requestID: strings.Repeat("d", 32)}
			synctest.Test(t, func(t *testing.T) {
				attempts, reboots := 0, 0
				writeImage := func(ctx context.Context, _, _ string) error {
					attempts++
					if recover && attempts == 2 {
						return nil
					}
					transfer, _, stop := progressContext(ctx)
					defer stop()
					<-transfer.Done()
					return context.Cause(transfer)
				}
				runner := func(_ context.Context, name string, _ ...string) error {
					if name == "systemctl" {
						reboots++
					}
					return nil
				}
				started := time.Now()
				err := installWithImage(context.Background(), target, request, runner, writeImage)
				if recover {
					if err != nil || attempts != 2 || reboots != 1 || time.Since(started) != imageStallTimeout+5*time.Second {
						t.Fatalf("recovery: attempts=%d reboots=%d error=%v", attempts, reboots, err)
					}
				} else if !errors.Is(err, context.DeadlineExceeded) || attempts != 3 || reboots != 0 || time.Since(started) != 3*imageStallTimeout+15*time.Second {
					t.Fatalf("exhaustion: attempts=%d reboots=%d error=%v", attempts, reboots, err)
				}
				complete, err := installermedia.Installed(target, request.requestID)
				if err != nil || complete != recover {
					t.Fatalf("completion=%t error=%v", complete, err)
				}
			})
		})
	}
}

func TestInstallDoesNotRetryParentCancellation(t *testing.T) {
	target := installerTemplate(t)
	request := provisionRequest{requestID: strings.Repeat("e", 32)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attempts := 0
	writeImage := func(ctx context.Context, _, _ string) error {
		attempts++
		cancel()
		return ctx.Err()
	}
	runner := func(context.Context, string, ...string) error { return errors.New("command after cancellation") }
	if err := installWithImage(ctx, target, request, runner, writeImage); !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("cancellation: attempts=%d error=%v", attempts, err)
	}
}

func TestExecuteCommandReapsTimedOutChild(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := executeCommand(ctx, os.Args[0], "-test.run=^TestInstallerCommandChild$", "--", "wait-for-cancel")
	var exitErr *exec.ExitError
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &exitErr) || exitErr.ProcessState == nil {
		t.Fatalf("child was not reaped with deadline cause: %v", err)
	}
}

func TestInstallerCommandChild(t *testing.T) {
	if os.Args[len(os.Args)-1] == "wait-for-cancel" {
		time.Sleep(time.Hour)
		t.Fatal("child was not canceled")
	}
}

func TestInstallRetriesPartiallyWrittenDisk(t *testing.T) {
	t.Parallel()
	target := installerTemplate(t)
	request := provisionRequest{requestID: strings.Repeat("f", 32)}
	// Preserve the GPT signature but corrupt its CRC, as an interrupted write
	// can do. Only replacing the raw disk makes it usable.
	file, err := os.OpenFile(target, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	var header [92]byte
	if _, err := file.ReadAt(header[:], 512); err != nil {
		t.Fatal(errors.Join(err, file.Close()))
	}
	broken := header
	binary.LittleEndian.PutUint32(broken[16:20], binary.LittleEndian.Uint32(header[16:20])^1)
	if _, err := file.WriteAt(broken[:], 512); err != nil {
		t.Fatal(errors.Join(err, file.Close()))
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	commands := 0
	runner := func(_ context.Context, _ string, _ ...string) error { commands++; return nil }
	writeImage := func(context.Context, string, string) error {
		file, err := os.OpenFile(target, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		_, writeErr := file.WriteAt(header[:], 512)
		return errors.Join(writeErr, file.Close())
	}
	if err := installWithImage(context.Background(), target, request, runner, writeImage); err != nil {
		t.Fatal(err)
	}
	if commands != 5 {
		t.Fatalf("incomplete disk skipped installation: %d commands", commands)
	}
	if completed, err := installermedia.Installed(target, request.requestID); err != nil || !completed {
		t.Fatalf("repaired installation: completed=%t error=%v", completed, err)
	}
}
