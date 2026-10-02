// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestNVConfigPermissionsDefaultsAndPersistence(t *testing.T) {
	store, path := openTestStore(t, ZeroTrust)
	pci := make([]byte, 12)
	binary.BigEndian.PutUint32(pci, 1<<31) // MFT sriov_valid field
	binary.BigEndian.PutUint32(pci[4:], 0x80000001)
	if _, status, err := store.NVConfig(t.Context(), Host, NVGlobalPCI, true, false, pci); err != nil || status != NVWriteDenied {
		t.Fatalf("restricted host write: status=%d, %v", status, err)
	}
	if _, status, err := store.NVConfig(t.Context(), DPU, NVGlobalPCI, true, false, pci); err != nil || status != 0 {
		t.Fatalf("DPU write: status=%d, %v", status, err)
	}
	if err := store.Close(); err != nil {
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
	for _, role := range []Role{Host, DPU} {
		out, status, err := reopened.NVConfig(t.Context(), role, NVGlobalPCI, false, false, make([]byte, 12))
		if err != nil || status != 0 || !bytes.Equal(out, pci) {
			t.Fatalf("persisted NVConfig role=%d: %x status=%d, %v", role, out, status, err)
		}
	}
	factory, status, err := reopened.NVConfig(t.Context(), Host, NVGlobalPCI, false, true, pci)
	if err != nil || status != 0 || binary.BigEndian.Uint32(factory[4:]) != 0x80000002 {
		t.Fatalf("factory state changed: %x status=%d, %v", factory, status, err)
	}
	if _, status, err := reopened.NVConfig(t.Context(), DPU, NVHostPrivilege, true, false, make([]byte, 4)); err != nil || status != 0 {
		t.Fatalf("grant: status=%d, %v", status, err)
	}
	// The real DPF dpuagent always ORs LIMITED with all four disable_* bits
	// (mstprivhost's -disable_rshim/-disable_tracer/-disable_counter_rd/
	// -disable_port_owner), not LIMITED alone.
	restrictAllFunctions := make([]byte, 4)
	binary.BigEndian.PutUint32(restrictAllFunctions, 0x1000000f)
	if _, status, err := reopened.NVConfig(t.Context(), DPU, NVHostPrivilege, true, false, restrictAllFunctions); err != nil || status != 0 {
		t.Fatalf("restrict with all function bits: status=%d, %v", status, err)
	}
	if out, status, err := reopened.NVConfig(t.Context(), DPU, NVHostPrivilege, false, false, make([]byte, 4)); err != nil || status != 0 || binary.BigEndian.Uint32(out) != 0x10000000 {
		t.Fatalf("post-restrict query: %x status=%d, %v", out, status, err)
	}
	if _, status, err := reopened.NVConfig(t.Context(), DPU, NVHostPrivilege, true, false, make([]byte, 4)); err != nil || status != 0 {
		t.Fatalf("grant: status=%d, %v", status, err)
	}
	if _, status, err := reopened.NVConfig(t.Context(), Host, NVGlobalPCI, true, false, factory); err != nil || status != 0 {
		t.Fatalf("trusted host write: status=%d, %v", status, err)
	}
	// A trusted host still cannot change its own privilege via MFT.
	if _, status, err := reopened.NVConfig(t.Context(), Host, NVHostPrivilege, true, false, make([]byte, 4)); err != nil || status != NVWriteDenied {
		t.Fatalf("host privilege write: status=%d, %v", status, err)
	}
	if _, status, err := reopened.NVConfig(t.Context(), Host, NVInternalCPU, true, false, make([]byte, 16)); err != nil || status != NVWriteDenied {
		t.Fatalf("host CPU mode write: status=%d, %v", status, err)
	}
}

func TestNVConfigInvalidWritesDoNotChangeState(t *testing.T) {
	store, _ := openTestStore(t, ZeroTrust)
	for _, tc := range []struct {
		name    string
		kind    uint32
		factory bool
		data    []byte
		status  byte
	}{
		{"factory privilege", NVHostPrivilege, true, make([]byte, 4), NVWriteDenied},
		{"unmodeled restriction bit", NVHostPrivilege, false, []byte{0x10, 0, 0, 0x10}, 7},
		{"short privilege", NVHostPrivilege, false, nil, 7},
		{"read only capability", NVGlobalPCICap, false, make([]byte, 20), NVWriteDenied},
		{"unknown TLV", 0xffff, false, make([]byte, 4), 4},
		{"CPU reserved field", NVInternalCPU, false, []byte{0, 0, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, 7},
		{"excess VF count", NVGlobalPCI, false, []byte{0, 0, 0, 0, 0x80, 0, 0, 33, 0, 0, 0, 0}, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, status, err := store.NVConfig(t.Context(), DPU, tc.kind, true, tc.factory, tc.data); err != nil || status != tc.status {
				t.Fatalf("status=%d, %v", status, err)
			}
			state, err := store.Query(t.Context())
			if err != nil || state != (Snapshot{Mode: ZeroTrust, Generation: 1}) {
				t.Fatalf("rejected write changed state: %+v, %v", state, err)
			}
		})
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.NVConfig(t.Context(), DPU, NVHostPrivilege, false, false, make([]byte, 4)); err == nil {
		t.Fatal("storage failure acknowledged")
	}
}

func TestNVResetPersistsDefaultsWithoutChangingActiveMode(t *testing.T) {
	store, path := openTestStore(t, ZeroTrust)
	for kind, data := range map[uint32][]byte{NVInternalCPU: make([]byte, 16), NVGlobalPCI: make([]byte, 12)} {
		if _, status, err := store.NVConfig(t.Context(), DPU, kind, true, false, data); err != nil || status != 0 {
			t.Fatalf("write %x: status=%d err=%v", kind, status, err)
		}
	}
	if status, err := store.ResetNVConfig(t.Context(), Host); err != nil || status != NVWriteDenied {
		t.Fatalf("host reset: %d %v", status, err)
	}
	if out, status, err := store.NVConfig(t.Context(), DPU, NVInternalCPU, false, false, make([]byte, 16)); err != nil || status != 0 || binary.BigEndian.Uint32(out) != 0 {
		t.Fatalf("denied reset mutated pending state: %x %d %v", out, status, err)
	}
	if status, err := store.ResetNVConfig(t.Context(), DPU); err != nil || status != 0 {
		t.Fatalf("DPU reset: %d %v", status, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResetNVConfig(t.Context(), DPU); err == nil {
		t.Fatal("closed store reset acknowledged")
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
	for kind, size := range map[uint32]int{NVInternalCPU: 16, NVGlobalPCI: 12} {
		got, status, err := reopened.NVConfig(t.Context(), DPU, kind, false, false, make([]byte, size))
		if err != nil || status != 0 {
			t.Fatalf("read reset state: %d %v", status, err)
		}
		want, status, err := reopened.NVConfig(t.Context(), DPU, kind, false, true, make([]byte, size))
		if err != nil || status != 0 || !bytes.Equal(got, want) {
			t.Fatalf("reset %x not persisted: %x want %x status=%d err=%v", kind, got, want, status, err)
		}
	}
	state, err := reopened.Query(t.Context())
	if err != nil || state.Mode != ZeroTrust {
		t.Fatalf("active mode changed: %+v %v", state, err)
	}
}
