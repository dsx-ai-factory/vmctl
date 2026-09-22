// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/binary"
	"encoding/json"
	"testing"
)

func TestVPDReportsPersistedIdentityAfterMutationAndReopen(t *testing.T) {
	store, filesystem := openTestStore(t, ZeroTrust)
	initial, err := store.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	vpd := initial.VPD()
	if vpd[0] != 0x82 {
		t.Fatal("missing VPD identifier")
	}
	start := 3 + int(binary.LittleEndian.Uint16(vpd[1:]))
	if string(vpd[3:start]) != "vmctl mlx5 device" || vpd[start] != 0x90 {
		t.Fatal("invalid product identifier or read-only records")
	}
	end := start + 3 + int(binary.LittleEndian.Uint16(vpd[start+1:]))
	fields := map[string]string{}
	for pos := start + 3; pos < end; {
		if pos+3 > end || pos+3+int(vpd[pos+2]) > end {
			t.Fatal("truncated VPD record")
		}
		length := int(vpd[pos+2])
		fields[string(vpd[pos:pos+2])] = string(vpd[pos+3 : pos+3+length])
		pos += 3 + length
	}
	if fields["SN"] != initial.Serial || fields["PN"] != "VM-MLX5-BF2" || len(fields["RV"]) != 1 || vpd[end] != 0x78 {
		t.Fatalf("identity records: %+v", fields)
	}
	var sum byte
	for _, value := range vpd[:end] {
		sum += value
	}
	if sum != 0 {
		t.Fatal("invalid VPD checksum")
	}
	response, err := store.Handle(t.Context(), DPU, Request{Operation: SetMode, ID: 1, Generation: initial.Generation, Mode: TrustedHost})
	if err != nil || response.Status != OK {
		t.Fatalf("mode update: %+v %v", response, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), filesystem)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	after, err := reopened.Activate(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if after.VPD() != vpd || after.Mode != TrustedHost {
		t.Fatal("firmware update or reset changed board identity")
	}
}

func TestPersistedSerialValidationFailsClosed(t *testing.T) {
	for _, serial := range []string{"", "VM00112233445566778899AAB", "VM00112233445566778899AABBG", "MT00112233445566778899AABB", "VM00112233445566778899aabb"} {
		store, filesystem := openTestStore(t, ZeroTrust)
		state := store.copyState()
		state.Serial = serial
		data, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		if err := writeTestState(filesystem, data); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(t.Context(), filesystem); err == nil || err.Error() != "Device firmware state is invalid" {
			t.Fatalf("serial %q: %v", serial, err)
		}
	}
}
