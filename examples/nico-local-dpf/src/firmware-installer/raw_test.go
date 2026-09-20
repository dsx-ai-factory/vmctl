// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
)

func TestRawBFBResumesInterruptedCompressedStream(t *testing.T) {
	directory := t.TempDir()
	raw := make([]byte, 2*1024*1024)
	if _, err := rand.New(rand.NewSource(1)).Read(raw); err != nil {
		t.Fatal(err)
	}
	rawPath, inventory := filepath.Join(directory, "raw"), filepath.Join(directory, "inventory.json")
	bundlePath, target := filepath.Join(directory, "os.bfb"), filepath.Join(directory, "target")
	for name, contents := range map[string][]byte{rawPath: raw, inventory: []byte(`{"Members":[]}`), target: make([]byte, len(raw))} {
		if err := os.WriteFile(name, contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := installermedia.CreateBFB(rawPath, inventory, bundlePath); err != nil {
		t.Fatal(err)
	}
	bundle, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	step := len(bundle) / 3
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := int(requests.Add(1))
		if attempt > 3 {
			t.Errorf("unexpected download restart: request %d", attempt)
			http.Error(w, "too many requests", http.StatusBadRequest)
			return
		}
		start := (attempt - 1) * step
		w.Header().Set("ETag", `"original-bfb"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(bundle)-start))
		if attempt > 1 {
			if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", start) || r.Header.Get("If-Range") != `"original-bfb"` {
				t.Errorf("resume request: Range=%q If-Range=%q", r.Header.Get("Range"), r.Header.Get("If-Range"))
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(bundle)-1, len(bundle)))
			w.WriteHeader(http.StatusPartialContent)
		} else if r.Header.Get("Range") != "" {
			t.Errorf("initial request has Range=%q", r.Header.Get("Range"))
		}
		end := len(bundle)
		if attempt < 3 {
			end = start + step // Deliberately close before the declared Content-Length.
		}
		if _, err := w.Write(bundle[start:end]); err != nil {
			t.Errorf("serve BFB: %v", err)
		}
	}))
	defer server.Close()
	if err := writeRawBFB(context.Background(), target, server.URL); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) || requests.Load() != 3 {
		t.Fatalf("resumed installation: matching disk=%t requests=%d", bytes.Equal(got, raw), requests.Load())
	}
}

func TestInstallCompressedRawBFB(t *testing.T) {
	raw := installerTemplate(t)
	directory := t.TempDir()
	inventory, bundle := filepath.Join(directory, "inventory.json"), filepath.Join(directory, "os.bfb")
	if err := os.WriteFile(inventory, []byte(`{"Members":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installermedia.CreateBFB(raw, inventory, bundle); err != nil {
		t.Fatal(err)
	}
	rawInfo, err := os.Stat(raw)
	if err != nil {
		t.Fatal(err)
	}
	bundleInfo, err := os.Stat(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if bundleInfo.Size() >= rawInfo.Size()/4 {
		t.Fatalf("compressed fixture BFB is unexpectedly large: %d of %d bytes", bundleInfo.Size(), rawInfo.Size())
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		http.ServeFile(w, r, bundle)
	}))
	defer server.Close()
	target := installerTemplate(t)
	ctx := context.Background()
	var commands []string
	runner := func(_ context.Context, name string, arguments ...string) error {
		commands = append(commands, strings.Join(append([]string{name}, arguments...), " "))
		return nil
	}
	request := provisionRequest{requestID: strings.Repeat("c", 32), bfbURL: server.URL + "/os.bfb"}
	if err := install(ctx, target, request, runner); err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatalf("download requests=%d, want 1", requests)
	}
	expected := []string{"sgdisk -epv " + target, "partprobe " + target, "sync", "blockdev --flushbufs " + target, "systemctl reboot"}
	if !slices.Equal(commands, expected) {
		t.Fatalf("installer commands=%q, want %q", commands, expected)
	}
	if complete, err := installermedia.Installed(target, request.requestID); err != nil || !complete {
		t.Fatalf("completion=%t error=%v", complete, err)
	}
	if err := install(ctx, target, request, runner); err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatalf("completed install repeated the download: requests=%d", requests)
	}
	if !slices.Equal(commands, append(expected, "systemctl reboot")) {
		t.Fatalf("completed install repeated disk operations: %q", commands)
	}
}
