// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/binary"
	"testing"
)

func TestSixteenVFsPersistAndBecomeEffectiveOnlyOnHostReset(t *testing.T) {
	store, filesystem := openTestStore(t, ZeroTrust)
	data := make([]byte, 12)
	binary.BigEndian.PutUint32(data, 1<<31)
	binary.BigEndian.PutUint32(data[4:], 1<<31|16)
	if _, status, err := store.NVConfig(t.Context(), Host, NVGlobalPCI, true, false, data); err != nil || status != NVWriteDenied {
		t.Fatalf("restricted host changed VF capacity: status=%d error=%v", status, err)
	}
	if _, status, err := store.NVConfig(t.Context(), DPU, NVGlobalPCI, true, false, data); err != nil || status != 0 {
		t.Fatalf("save DPF VF capacity: status=%d error=%v", status, err)
	}
	before, err := store.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if before.Saved.Functions() != 16 || before.Effective.Functions() != 2 {
		t.Fatalf("saved capacity applied before host reset: %+v", before)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(t.Context(), filesystem)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	active, err := store.Activate(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if active.Effective.Functions() != 16 {
		t.Fatalf("reset did not activate saved capacity: %+v", active)
	}
	if decoded, ok := PCIFromWord(active.Effective.Word()); !ok || decoded != active.Effective {
		t.Fatalf("guest cannot decode activated capacity: %+v valid=%v", decoded, ok)
	}
}
