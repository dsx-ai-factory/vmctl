// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"io/fs"
	"os"
	"sync"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func openTestStore(t *testing.T, mode Mode) (*Store, device.FileSystem) {
	t.Helper()
	path := testfs.New(t)
	if err := Initialize(t.Context(), path, mode); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s, path
}

func TestModeAuthorityAndPersistence(t *testing.T) {
	s, path := openTestStore(t, ZeroTrust)
	for _, role := range []Role{Host, DPU} {
		r, err := s.Handle(t.Context(), role, Request{Operation: QueryMode, ID: 1})
		if err != nil || r.Status != OK || r.Mode != ZeroTrust || r.Generation != 1 {
			t.Fatalf("query %d: %+v, %v", role, r, err)
		}
	}
	request := Request{Operation: SetMode, ID: 2, Mode: TrustedHost, Generation: 1}
	r, err := s.Handle(t.Context(), Host, request)
	if err != nil || r.Status != Denied || r.Generation != 1 {
		t.Fatalf("host privilege escalation: %+v, %v", r, err)
	}
	r, err = s.Handle(t.Context(), DPU, request)
	if err != nil || r.Status != OK || r.Mode != TrustedHost || r.Generation != 2 {
		t.Fatalf("DPU change: %+v, %v", r, err)
	}
	// A stale host request cannot overwrite the DPU's accepted update.
	request.ID, request.Mode = 3, ZeroTrust
	r, err = s.Handle(t.Context(), Host, request)
	if err != nil || r.Status != Conflict || r.Generation != 2 {
		t.Fatalf("stale host: %+v, %v", r, err)
	}
	request.Generation = 2
	r, err = s.Handle(t.Context(), Host, request)
	if err != nil || r.Status != OK || r.Mode != ZeroTrust || r.Generation != 3 {
		t.Fatalf("trusted host: %+v, %v", r, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	}()
	state, err := reopened.Query(t.Context())
	if err != nil || state != (Snapshot{Mode: ZeroTrust, Generation: 3}) {
		t.Fatalf("restart lost mode: %+v, %v", state, err)
	}
	if err := Initialize(t.Context(), path, TrustedHost); !errors.Is(err, os.ErrExist) {
		t.Fatalf("reinitialization: %v", err)
	}
}

func TestConcurrentModeUpdatesHaveOneWinner(t *testing.T) {
	s, _ := openTestStore(t, TrustedHost)
	var wg sync.WaitGroup
	results := make(chan Response, 2)
	for _, store := range []*Store{s, s} {
		wg.Go(func() {
			r, err := store.Handle(t.Context(), DPU, Request{Operation: SetMode, ID: 1, Mode: ZeroTrust, Generation: 1})
			if err != nil {
				t.Error(err)
				return
			}
			results <- r
		})
	}
	wg.Wait()
	close(results)
	counts := map[Status]int{}
	for r := range results {
		counts[r.Status]++
	}
	if counts[OK] != 1 || counts[Conflict] != 1 {
		t.Fatalf("concurrent results: %v", counts)
	}
}

func TestStateFailuresDoNotInitializeOrAcknowledge(t *testing.T) {
	path := testfs.New(t)
	if _, err := Open(t.Context(), path); err == nil {
		t.Fatal("missing state was initialized")
	}
	if _, err := fs.Stat(path, StateFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing state created: %v", err)
	}
	if err := writeTestState(path, []byte("broken firmware state")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), path); err == nil {
		t.Fatal("corrupt state accepted")
	}
	s, _ := openTestStore(t, ZeroTrust)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Handle(t.Context(), DPU, Request{Operation: SetMode, ID: 1, Mode: TrustedHost, Generation: 1}); err == nil {
		t.Fatal("failed storage acknowledged")
	}
}

func TestModeDiagnostics(t *testing.T) {
	err := Initialize(t.Context(), testfs.New(t), 0)
	const expected = "Device initialization requires trusted-host or zero-trust mode"
	if err == nil || err.Error() != expected || diagnostic.Primary(err).Code != diagnostic.CodeInvalidInput {
		t.Fatalf("diagnostic: %v", err)
	}
	_, err = NewMailbox("unknown", nil)
	if err == nil || err.Error() != "Device control mailbox requires a host, dpu, or server port and peer membership" {
		t.Fatalf("mailbox diagnostic: %v", err)
	}
}

func writeTestState(filesystem device.FileSystem, data []byte) error {
	file, err := filesystem.OpenFile(StateFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	return errors.Join(writeErr, file.Close())
}
