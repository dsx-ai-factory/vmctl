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
	if err := install(context.Background(), target, request, runner); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"qemu-img", "convert", "-p", "-m", "1", "-f", "qcow2", "-O", "raw", "-S", "0", request.bfbURL, target},
		{"sync"},
		{"qemu-img", "compare", "-f", "qcow2", "-F", "raw", request.bfbURL, target},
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
	if err := install(context.Background(), target, request, runner); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(commands, [][]string{{"systemctl", "reboot"}}) {
		t.Fatalf("completed installation replayed disk writes: %#v", commands)
	}
}

func TestInstallImageCommandsHaveDeadline(t *testing.T) {
	t.Parallel()
	runner := func(ctx context.Context, name string, arguments ...string) error {
		if name == "qemu-img" {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatalf("%s has no deadline; a stalled transfer cannot reach the retry loop", arguments[0])
			}
		}
		return nil
	}
	request := provisionRequest{requestID: strings.Repeat("c", 32), bfbURL: "http://192.168.50.250:30085/bfb/nico.bfb"}
	if err := install(context.Background(), installerTemplate(t), request, runner); err != nil {
		t.Fatal(err)
	}
}

func TestInstallRetriesStalledImageCommands(t *testing.T) {
	for _, operation := range []string{"convert", "compare"} {
		for _, recover := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/recover=%t", operation, recover), func(t *testing.T) {
				target := installerTemplate(t)
				request := provisionRequest{requestID: strings.Repeat("d", 32), bfbURL: "http://192.168.50.250:30085/bfb/nico.bfb"}
				synctest.Test(t, func(t *testing.T) {
					attempts, reboots := 0, 0
					runner := func(ctx context.Context, name string, args ...string) error {
						if name == "systemctl" {
							reboots++
						}
						if name == "qemu-img" && args[0] == operation {
							attempts++
							if !recover || attempts == 1 {
								<-ctx.Done()
								return ctx.Err()
							}
						}
						return nil
					}
					started := time.Now()
					err := install(context.Background(), target, request, runner)
					if recover {
						if err != nil || attempts != 2 || reboots != 1 {
							t.Fatalf("recovery: attempts=%d reboots=%d error=%v", attempts, reboots, err)
						}
						if elapsed := time.Since(started); elapsed != imageCommandTimeout+5*time.Second {
							t.Fatalf("retry time=%s", elapsed)
						}
					} else {
						if !errors.Is(err, context.DeadlineExceeded) || attempts != 3 || reboots != 0 {
							t.Fatalf("exhaustion: attempts=%d reboots=%d error=%v", attempts, reboots, err)
						}
						if elapsed := time.Since(started); elapsed != 3*imageCommandTimeout+15*time.Second {
							t.Fatalf("exhaustion time=%s", elapsed)
						}
					}
					completed, err := installermedia.Installed(target, request.requestID)
					if err != nil || completed != recover {
						t.Fatalf("completion marker=%t error=%v", completed, err)
					}
				})
			})
		}
	}
}

func TestInstallDoesNotRetryParentCancellation(t *testing.T) {
	for _, operation := range []string{"convert", "compare"} {
		t.Run(operation, func(t *testing.T) {
			target := installerTemplate(t)
			request := provisionRequest{requestID: strings.Repeat("e", 32)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			canceled := false
			runner := func(commandCtx context.Context, name string, args ...string) error {
				if canceled || name == "systemctl" {
					t.Fatalf("command after cancellation: %s %v", name, args)
				}
				if name == "qemu-img" && args[0] == operation {
					canceled = true
					cancel()
					return commandCtx.Err()
				}
				return nil
			}
			if err := install(ctx, target, request, runner); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled install: %v", err)
			}
			completed, err := installermedia.Installed(target, request.requestID)
			if err != nil || completed {
				t.Fatalf("canceled completion marker=%t error=%v", completed, err)
			}
		})
	}
}

func TestImageCommandTimeoutDiagnostic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cause := errors.New("child reaped")
		err := runImageCommand(context.Background(), func(ctx context.Context, _ string, _ ...string) error {
			<-ctx.Done()
			return cause
		}, "compare")
		var detail *diagnostic.Error
		if !errors.As(err, &detail) || detail.Code != diagnostic.CodeTimeout || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, cause) {
			t.Fatalf("timeout lost classification or cause: %v", err)
		}
		want := "BFB image operation timed out\n  operation: compare\n  time limit: 5m0s\n  system error:\n    context deadline exceeded\n    child reaped"
		if err.Error() != want {
			t.Fatalf("diagnostic=%q, want %q", err.Error(), want)
		}
	})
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
	// can do. Only the converter's replacement of the disk makes it usable.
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
	runner := func(_ context.Context, name string, args ...string) error {
		commands++
		if name == "qemu-img" && args[0] == "convert" {
			file, err := os.OpenFile(target, os.O_RDWR, 0)
			if err != nil {
				return err
			}
			_, writeErr := file.WriteAt(header[:], 512)
			return errors.Join(writeErr, file.Close())
		}
		return nil
	}
	if err := install(context.Background(), target, request, runner); err != nil {
		t.Fatal(err)
	}
	if commands != 8 {
		t.Fatalf("incomplete disk skipped installation: %d commands", commands)
	}
	if completed, err := installermedia.Installed(target, request.requestID); err != nil || !completed {
		t.Fatalf("repaired installation: completed=%t error=%v", completed, err)
	}
}
