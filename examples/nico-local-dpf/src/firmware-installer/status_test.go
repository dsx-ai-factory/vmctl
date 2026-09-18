// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
)

func TestInstalledOSStatusRequiresOwnDiskAndMarker(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "INSTALLED")
	id := strings.Repeat("a", 32)
	rootOK := func(string) error { return nil }
	if _, err := installedOSStatus("/dev/vda", marker, rootOK); err == nil {
		t.Fatal("missing marker accepted")
	}
	if err := os.WriteFile(marker, []byte(id+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	wrongRoot := errors.New("still booted from installer")
	if _, err := installedOSStatus("/dev/vda", marker, func(string) error { return wrongRoot }); !errors.Is(err, wrongRoot) {
		t.Fatalf("installer root accepted: %v", err)
	}
	status, err := installedOSStatus("/dev/vda", marker, rootOK)
	if err != nil || status.Phase != "booted" || status.RequestID != id {
		t.Fatalf("boot status: %+v %v", status, err)
	}
	if err := os.WriteFile(marker, []byte("not-a-request\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := installedOSStatus("/dev/vda", marker, rootOK); err == nil {
		t.Fatal("invalid marker accepted")
	}
}

func TestStatusEndpointIsReadOnly(t *testing.T) {
	s := &statusHandler{status: installermedia.Status{RequestID: strings.Repeat("b", 32), Phase: "installing"}}
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", installermedia.StatusPath, 200}, {"POST", installermedia.StatusPath, 405}, {"GET", "/", 404},
	} {
		response := httptest.NewRecorder()
		s.ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
		if response.Code != tc.code {
			t.Fatalf("%s %s: %d", tc.method, tc.path, response.Code)
		}
		if tc.code == 200 && response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("status can be cached")
		}
	}
}

func TestInstallerFailureRemainsObservable(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := strings.Repeat("c", 32)
	s := &statusHandler{status: installermedia.Status{RequestID: id, Phase: "installing"}}
	want := errors.New("disk write failed")
	finished := make(chan error, 1)
	go func() { finished <- serveStatus(ctx, listener, s, func(context.Context) error { return want }) }()
	t.Cleanup(func() {
		cancel()
		if err := <-finished; !errors.Is(err, want) {
			t.Errorf("lost installer failure: %v", err)
		}
	})
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(3 * time.Second)
	for {
		response, err := client.Get("http://" + listener.Addr().String() + installermedia.StatusPath)
		if err != nil {
			t.Fatal(err)
		}
		var status installermedia.Status
		err = errors.Join(json.NewDecoder(response.Body).Decode(&status), response.Body.Close())
		if err != nil {
			t.Fatal(err)
		}
		if status.Phase == "failed" {
			if status.RequestID != id || status.Error != want.Error() {
				t.Fatalf("failure: %+v", status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("installation failure never exposed")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestReadOnlyBootStatusSurvivesFreshProcess(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "INSTALLED")
	id := strings.Repeat("d", 32)
	if err := os.WriteFile(marker, []byte(id+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s := &statusHandler{boot: func() (installermedia.Status, error) {
			return installedOSStatus("/dev/vda", marker, func(string) error { return nil })
		}}
		response := httptest.NewRecorder()
		s.ServeHTTP(response, httptest.NewRequest("GET", installermedia.StatusPath, nil))
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"phase":"booted"`) {
			t.Fatal(response.Body.String())
		}
	}
	raw, err := os.ReadFile(marker)
	if err != nil || string(raw) != id+"\n" {
		t.Fatalf("status probe changed completion: %q %v", raw, err)
	}
}

func TestStatusOnlyServerNeverRunsInstaller(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &statusHandler{boot: func() (installermedia.Status, error) {
		return installermedia.Status{RequestID: strings.Repeat("e", 32), Phase: "booted"}, nil
	}}
	finished := make(chan error, 1)
	go func() { finished <- serveStatus(ctx, listener, s, nil) }()
	t.Cleanup(func() {
		cancel()
		if err := <-finished; err != nil {
			t.Error(err)
		}
	})
	client := &http.Client{Timeout: time.Second}
	response, err := client.Get("http://" + listener.Addr().String() + installermedia.StatusPath)
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.Copy(io.Discard, response.Body)
	if err := errors.Join(readErr, response.Body.Close()); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatal(response.Status)
	}
}
