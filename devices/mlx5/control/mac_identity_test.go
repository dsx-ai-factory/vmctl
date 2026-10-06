// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestFactoryMACQueriesSurviveResetAndReopen(t *testing.T) {
	store, path := openTestStore(t, ZeroTrust)
	configuration, err := store.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mac := configuration.MAC(0)
	check := func() {
		t.Helper()
		for _, role := range []Role{Host, DPU} {
			for _, factory := range []bool{false, true} {
				data, status, err := store.NVConfig(t.Context(), role, NVBaseMACGUID, false, factory, make([]byte, 64))
				if err != nil {
					t.Fatal(err)
				}
				if status != 0 || len(data) != 16 || !bytes.Equal(data[2:8], mac[:]) || !bytes.Equal(data[8:], make([]byte, 8)) {
					t.Fatalf("identity: %x status %d", data, status)
				}
				cap, status, err := store.NVConfig(t.Context(), role, NVBaseMACGUIDCap, false, factory, make([]byte, 64))
				if err != nil {
					t.Fatal(err)
				}
				if status != 0 || len(cap) != 8 || binary.BigEndian.Uint32(cap) != 1<<31 || binary.BigEndian.Uint32(cap[4:]) != 256 {
					t.Fatalf("capacity: %x status %d", cap, status)
				}
			}
		}
	}
	check()
	if status, err := store.ResetNVConfig(t.Context(), DPU); err != nil || status != 0 {
		t.Fatalf("reset: %d %v", status, err)
	}
	check()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	check()
}

func TestFactoryMACRejectsWritesAndShortReads(t *testing.T) {
	store, _ := openTestStore(t, ZeroTrust)
	before, err := store.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []uint32{NVBaseMACGUID, NVBaseMACGUIDCap} {
		if NVSupport(kind) != 1 {
			t.Fatalf("write capability advertised: %x", kind)
		}
		for _, role := range []Role{Host, DPU} {
			for _, factory := range []bool{false, true} {
				if _, status, err := store.NVConfig(t.Context(), role, kind, true, factory, make([]byte, 64)); err != nil || status != NVWriteDenied {
					t.Fatalf("write: %d %v", status, err)
				}
				if _, status, err := store.NVConfig(t.Context(), role, kind, false, factory, make([]byte, 4)); err != nil || status != 7 {
					t.Fatalf("short read: %d %v", status, err)
				}
			}
		}
	}
	after, err := store.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatal("read-only identity queries changed state")
	}
}
