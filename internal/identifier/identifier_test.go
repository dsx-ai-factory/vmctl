// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package identifier

import (
	"encoding/base64"
	"errors"
	"testing"
)

func TestResolveDockerStylePrefix(t *testing.T) {
	candidates := []Candidate{
		{ID: "aa000000-0000-4000-8000-000000000000", Name: "one"},
		{ID: "ab000000-0000-4000-8000-000000000000", Name: "two"},
		{ID: "bb000000-0000-4000-8000-000000000000", Name: "three"},
		{ID: "cc000000-0000-4000-8000-000000000000", Name: "four"},
	}

	got, err := Resolve("b", candidates)
	if err != nil || got.Name != "three" {
		t.Fatalf("Resolve(b) = %#v, %v", got, err)
	}

	_, err = Resolve("a", candidates)
	var ambiguous *AmbiguousError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("Resolve(a) error = %v, want AmbiguousError", err)
	}
	if len(ambiguous.Matches) != 2 {
		t.Fatalf("ambiguous matches = %d, want 2", len(ambiguous.Matches))
	}
}

func TestResolveExactNamePrecedesPrefix(t *testing.T) {
	candidates := []Candidate{
		{ID: "deadbeef-0000-4000-8000-000000000000", Name: "db"},
		{ID: "db000000-0000-4000-8000-000000000000", Name: "other"},
	}
	got, err := Resolve("db", candidates)
	if err != nil || got.Name != "db" {
		t.Fatalf("Resolve(db) = %#v, %v", got, err)
	}
}

func TestNewProducesDistinctUUIDs(t *testing.T) {
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	b, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || len(a) != 36 || len(b) != 36 {
		t.Fatalf("unexpected UUIDs %q and %q", a, b)
	}
}

func TestNewCompactProducesDistinctPathSafeIdentifiers(t *testing.T) {
	a, err := NewCompact()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewCompact()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || len(a) != 22 || len(b) != 22 {
		t.Fatalf("unexpected compact identifiers %q and %q", a, b)
	}
	for _, value := range []string{a, b} {
		decoded, err := base64.RawURLEncoding.DecodeString(value)
		if err != nil || len(decoded) != 16 {
			t.Fatalf("compact identifier %q decoded to %d bytes with error %v", value, len(decoded), err)
		}
	}
}
