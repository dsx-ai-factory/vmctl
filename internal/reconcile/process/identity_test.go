// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package process

import (
	"os"
	"testing"
)

func TestInspectorReadsPIDStartTimeAndHostBoot(t *testing.T) {
	inspector := Inspector{ReadFile: func(path string) ([]byte, error) {
		switch path {
		case hostBootIDPath:
			return []byte("boot-one\n"), nil
		case "/proc/42/stat":
			return []byte("42 (vm worker) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 987 21"), nil
		default:
			return nil, os.ErrNotExist
		}
	}}
	identity, err := inspector.Identity(42)
	if err != nil {
		t.Fatal(err)
	}
	if identity.PID != 42 || identity.StartTime != 987 || identity.HostBootID != "boot-one" || identity.State != 'S' {
		t.Fatalf("identity = %#v", identity)
	}
}

func TestInspectorMatchRejectsReusedAndMissingPIDs(t *testing.T) {
	missing := Inspector{ReadFile: func(path string) ([]byte, error) {
		if path == hostBootIDPath {
			return []byte("boot-one\n"), nil
		}
		return nil, os.ErrNotExist
	}}
	matched, _, err := missing.Match(Identity{PID: 42, StartTime: 987, HostBootID: "boot-one"})
	if err != nil || matched {
		t.Fatalf("missing Match() = %t, %v", matched, err)
	}

	reused := Inspector{ReadFile: func(path string) ([]byte, error) {
		switch path {
		case hostBootIDPath:
			return []byte("boot-two\n"), nil
		case "/proc/42/stat":
			return []byte("42 (vm worker) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 999 21"), nil
		default:
			return nil, os.ErrNotExist
		}
	}}
	matched, observed, err := reused.Match(Identity{PID: 42, StartTime: 987, HostBootID: "boot-one"})
	if err != nil || matched || observed.StartTime != 999 || observed.HostBootID != "boot-two" {
		t.Fatalf("reused Match() = %t, %#v, %v", matched, observed, err)
	}
}

func TestInspectorRejectsIncompleteSavedIdentity(t *testing.T) {
	_, _, err := Live().Match(Identity{PID: 42})
	if err == nil {
		t.Fatalf("Match() error = %v", err)
	}
}
