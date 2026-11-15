// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package identity

import "testing"

func TestImportExistingKeyAndCompareComments(t *testing.T) {
	id, err := Ensure(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, err := ImportKey(id.PrivateKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	public, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := SamePublicKey(public, id.PublicKey); err != nil {
		t.Fatal(err)
	}
	other, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	otherPublic, err := other.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := SamePublicKey(public, otherPublic); err == nil {
		t.Fatal("different keys accepted")
	}
	if err := SamePublicKey(public, public+otherPublic); err == nil {
		t.Fatal("multiple keys accepted")
	}
}
