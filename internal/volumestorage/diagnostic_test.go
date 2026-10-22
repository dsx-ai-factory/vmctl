// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package volumestorage

import "testing"

func TestMetadataMismatchDiagnostic(t *testing.T) {
	v := mediaFixture(t)
	if err := Write(v); err != nil {
		t.Fatal(err)
	}
	v.SizeBytes++
	_, err := Read(v)
	want := "managed media metadata is invalid\n  volume: volume\n  problem: saved identity, target or size does not match the volume"
	if err == nil || err.Error() != want {
		t.Fatalf("diagnostic=%v, want %q", err, want)
	}
}

func TestMetadataReplacementDiagnostic(t *testing.T) {
	v := mediaFixture(t)
	if err := Write(v); err != nil {
		t.Fatal(err)
	}
	v.OwnerTargetID = "other-target"
	err := Write(v)
	want := "managed media metadata is invalid\n  volume: volume\n  problem: existing metadata belongs to another upload"
	if err == nil || err.Error() != want {
		t.Fatalf("diagnostic=%v, want %q", err, want)
	}
}
