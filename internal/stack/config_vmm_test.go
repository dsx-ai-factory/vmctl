// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

func TestStackVMMBuildIDRoundTrip(t *testing.T) {
	for _, version := range []string{"0.5", "0.6", "0.7", "1.0"} {
		for _, tc := range []struct{ name, id string }{
			{"omitted", ""},
			{"hexadecimal", strings.Repeat("0123456789abcdef", 4)},
			{"quoted digits", strings.Repeat("0", 64)},
		} {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				source := fmt.Sprintf("version: %q\nname: lab\nnetworks: {lan: {}}\n", version)
				if tc.id != "" {
					source += fmt.Sprintf("vmm:\n  build_id: %q\n", tc.id)
				}
				config, err := decode("/work/lab/vm.yaml", []byte(source))
				if err != nil {
					t.Fatal(err)
				}
				if config.VMMBuildID() != tc.id || (config.VMM == nil) != (tc.id == "") {
					t.Fatalf("VMM = %#v, want build %q", config.VMM, tc.id)
				}
				normalized, err := Marshal(config)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(normalized), "vmm:") != (tc.id != "") {
					t.Fatalf("unexpected normalized configuration:\n%s", normalized)
				}
				again, err := decode(config.Source, normalized)
				if err != nil {
					t.Fatal(err)
				}
				if again.VMMBuildID() != tc.id {
					t.Fatalf("round-trip changed VMM build ID to %q", again.VMMBuildID())
				}
			})
		}
	}
}

func TestLegacyStackFormatsRejectVMM(t *testing.T) {
	for _, version := range []string{"", "0.1", "0.2", "0.3", "0.4"} {
		t.Run(version, func(t *testing.T) {
			id := strings.Repeat("a", 64)
			source := "name: lab\nnetworks: {lan: {}}\nvmm: {build_id: " + id + "}\n"
			if version != "" {
				source = fmt.Sprintf("version: %q\n", version) + source
			}
			const want = "vmm requires stack format 0.5 or later"
			if _, err := decode("/work/lab/vm.yaml", []byte(source)); err == nil || err.Error() != want {
				t.Fatalf("decode error = %v, want %q", err, want)
			}
			if _, err := Marshal(Config{Version: version, VMM: &VMMConfig{BuildID: id}}); err == nil || err.Error() != want {
				t.Fatalf("marshal error = %v, want %q", err, want)
			}
		})
	}
}

func TestStackVMMBuildIDValidation(t *testing.T) {
	const prefix = "version: \"0.5\"\nnetworks: {lan: {}}\n"
	const detail = "\n  field: vmm.build_id\n  problem: VMM build ID must contain exactly 64 lowercase hexadecimal characters" +
		"\n  hint: use the full build ID or omit vmm to inherit the project selection"
	const idProblem = "stack file is invalid\n  source: /work/lab/vm.yaml" + detail
	id := strings.Repeat("a", 64)
	for _, tc := range []struct{ name, declaration, want string }{
		{"null", "vmm: null", "line 3: vmm must be a mapping"},
		{"merged null", "<<: {vmm: null}", "line 3: vmm must be a mapping"},
		{"scalar", "vmm: " + id, "line 3: vmm must be a mapping"},
		{"sequence", "vmm: []", "line 3: vmm must be a mapping"},
		{"missing", "vmm: {}", "line 3: vmm.build_id is required"},
		{"unknown", "vmm: {build_id: " + id + ", other: true}", `line 3: field "other" is not supported in vmm`},
		{"duplicate", "vmm: {build_id: " + id + ", build_id: " + id + "}", "line 3: vmm.build_id is duplicated"},
		{"null ID", "vmm:\n  build_id: null", "line 4: vmm.build_id must be a string"},
		{"numeric ID", "vmm: {build_id: " + strings.Repeat("0", 64) + "}", "line 3: vmm.build_id must be a string"},
		{"boolean ID", "vmm: {build_id: true}", "line 3: vmm.build_id must be a string"},
		{"empty ID", "vmm: {build_id: ''}", idProblem},
		{"short ID", "vmm: {build_id: " + id[1:] + "}", idProblem},
		{"long ID", "vmm: {build_id: " + id + "0}", idProblem},
		{"uppercase ID", "vmm: {build_id: " + strings.ToUpper(id) + "}", idProblem},
		{"nonhex ID", "vmm: {build_id: " + id[1:] + "g}", idProblem},
		{"trailing space", "vmm: {build_id: '" + id + " '}", idProblem},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decode("/work/lab/vm.yaml", []byte(prefix+tc.declaration+"\n"))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("decode error = %v, want %q", err, tc.want)
			}
		})
	}
	path := writeConfig(t, prefix+"vmm: {build_id: main}\n")
	_, err := Load(path)
	want := "stack file is invalid\n  source: " + path + detail
	var cause *diagnostic.Error
	if err == nil || err.Error() != want || !errors.As(errors.Unwrap(err), &cause) || cause.Code != diagnostic.CodeInvalidInput {
		t.Fatalf("Load error = %v, want %q with a validation cause", err, want)
	}
}
