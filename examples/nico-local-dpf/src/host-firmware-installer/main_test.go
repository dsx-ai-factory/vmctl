// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRunInstallsNICoPublishedHostImageWithoutDPFMedia(t *testing.T) {
	image := make([]byte, 64)
	copy(image[:4], "QFI\xfb")
	binary.BigEndian.PutUint32(image[4:8], 3)
	binary.BigEndian.PutUint64(image[24:32], 32)
	digest := fmt.Sprintf("%x", sha256.Sum256(image))
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/host-image/disk.qcow2":
			if _, err := response.Write(image); err != nil {
				t.Errorf("serve image: %v", err)
			}
		default:
			http.NotFound(response, request)
		}
	}))
	defer server.Close()

	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte(strings.Repeat("x", 96)), 0600); err != nil {
		t.Fatal(err)
	}
	var commands []string
	runner := func(_ context.Context, name string, arguments ...string) error {
		commands = append(commands, strings.Join(append([]string{name}, arguments...), " "))
		return nil
	}
	if err := run(context.Background(), configuration{
		selection:  imageSelection{url: server.URL + "/host-image/disk.qcow2", sha256: digest},
		targetDisk: target,
		tempDir:    t.TempDir(),
		client:     server.Client(),
	}, runner); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	for offset, value := range raw[32:] {
		if value != 0 {
			t.Fatalf("target tail byte %d = %d", offset+32, value)
		}
	}
	if len(commands) != 8 {
		t.Fatalf("commands = %#v", commands)
	}
	if !strings.HasPrefix(commands[0], "qemu-img convert -p -f qcow2 -O raw -S 0 ") ||
		!strings.HasSuffix(commands[0], " "+target) {
		t.Fatalf("convert command = %q", commands[0])
	}
	if strings.Contains(commands[0], server.URL) {
		t.Fatalf("qemu-img used the HTTP block backend: %q", commands[0])
	}
	wantSuffix := []string{
		"sync",
		"qemu-img compare -f qcow2 -F raw " + strings.Fields(commands[0])[9] + " " + target,
		"sgdisk -epv " + target,
		"partprobe " + target,
		"sync",
		"blockdev --flushbufs " + target,
		"systemctl reboot",
	}
	if !reflect.DeepEqual(commands[1:], wantSuffix) {
		t.Fatalf("commands after convert = %#v, want %#v", commands[1:], wantSuffix)
	}
}

func TestRunRejectsHostImageChecksumMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		fmt.Fprint(response, "not the selected image")
	}))
	defer server.Close()

	runnerCalled := false
	err := run(context.Background(), configuration{
		selection:  imageSelection{url: server.URL + "/disk.qcow2", sha256: strings.Repeat("c", 64)},
		targetDisk: filepath.Join(t.TempDir(), "target"),
		tempDir:    t.TempDir(),
		client:     server.Client(),
	}, func(context.Context, string, ...string) error {
		runnerCalled = true
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("error = %v", err)
	}
	if runnerCalled {
		t.Fatal("installer command ran for a corrupt image")
	}
}

func TestSelectionFromNICoImagerCommandLine(t *testing.T) {
	sha := strings.Repeat("d", 64)
	selection, disk, err := selectionFromCommandLine(
		"console=ttyAMA0 image_url=http://192.168.49.201/host/disk.qcow2 image_sha=" + sha + " image_disk=/dev/sda rootfs_label=cloudimg-rootfs",
	)
	if err != nil {
		t.Fatal(err)
	}
	if selection.url != "http://192.168.49.201/host/disk.qcow2" || selection.sha256 != sha {
		t.Fatalf("selection = %#v", selection)
	}
	if disk != "/dev/sda" {
		t.Fatalf("disk = %q", disk)
	}
}

func TestSelectionRequiresNICoImageContract(t *testing.T) {
	for _, commandLine := range []string{
		"image_sha=" + strings.Repeat("a", 64) + " image_disk=/dev/sda",
		"image_url=http://192.168.49.201/disk.qcow2 image_disk=/dev/sda",
		"image_url=http://192.168.49.201/disk.qcow2 image_sha=" + strings.Repeat("a", 64) + " image_disk=/dev/vdb",
		"image_url=http://192.168.49.201/disk.qcow2 image_sha=" + strings.Repeat("a", 64) + " image_disk=",
	} {
		if _, _, err := selectionFromCommandLine(commandLine); err == nil {
			t.Fatalf("command line unexpectedly accepted: %s", commandLine)
		}
	}
}

func TestSelectionAllowsNativeAutomaticBootDiskSelection(t *testing.T) {
	sha := strings.Repeat("a", 64)
	selection, disk, err := selectionFromCommandLine(
		"qcow-imager.efi image_url=http://192.168.49.201/disk.qcow2 image_sha=" + sha + " rootfs_label=cloudimg-rootfs",
	)
	if err != nil {
		t.Fatal(err)
	}
	if disk != nicoHostDisk || selection.sha256 != sha || selection.url != "http://192.168.49.201/disk.qcow2" {
		t.Fatalf("automatic disk selection = %#v, %q", selection, disk)
	}
}

func TestQcowVirtualSizeRejectsNonQcowImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "image")
	if err := os.WriteFile(path, make([]byte, 32), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := qcowVirtualSize(path); err == nil || !strings.Contains(err.Error(), "not qcow2") {
		t.Fatalf("error = %v", err)
	}
}
