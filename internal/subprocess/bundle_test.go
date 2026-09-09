// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package subprocess

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/commandlog"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/invocation"
)

func TestFailureBundleCapturesOutputByDefaultAndRedactsEffectivePackerVariables(t *testing.T) {
	t.Setenv(DebugDirectoryEnvironment, "")
	secret := "secret-left,\"token\"\nsecret-right"
	encoded := `secret-left%!(PACKER_COMMA)"token"\nsecret-right`
	quotedEncoded := `secret-left%!(PACKER_COMMA)\"token\"\nsecret-right`
	ctx := invocation.WithProcessState(t.Context(), t.TempDir(), []string{
		"PATH=" + os.Getenv("PATH"), "PKR_VAR_inherited=" + secret,
	})
	ctx, bundle := commandlog.BeginFailureBundle(ctx, filepath.Join(t.TempDir(), "failures"), "image build", nil)
	commandlog.SetFailurePhase(ctx, "packer build")
	err := Run(ctx, Spec{
		Operation: "packer build", Executable: "sh",
		Arguments: []string{"-c", "printf 'stdout marker\\n'; printf '%s\\n' \"$PKR_VAR_inherited\"; printf '%s\\n' '" + encoded + "' '" + quotedEncoded + "'; printf 'nested stderr marker\\n' >&2; exit 23"},
		Stdout:    io.Discard, Stderr: io.Discard,
	})
	if err == nil {
		t.Fatal("failing subprocess succeeded")
	}
	result := bundle.Finish(err)
	if !errors.Is(result, err) {
		t.Fatalf("subprocess failure was lost: %v", result)
	}
	primary := diagnostic.Primary(result)
	var path string
	if primary != nil {
		for _, field := range primary.Fields {
			if field.Label == "failure bundle" {
				path = field.Value
			}
		}
	}
	if path == "" {
		t.Fatalf("missing failure bundle path: %v", result)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	text := string(data)
	for _, marker := range []string{"stdout marker", "nested stderr marker", "[redacted]", "packer build"} {
		if !strings.Contains(text, marker) {
			t.Fatalf("bundle missing %q", marker)
		}
	}
	for _, forbidden := range []string{secret, encoded, quotedEncoded, "secret-left", "secret-right", "PKR_VAR_inherited="} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("bundle retained a credential or environment value: %q", forbidden)
		}
	}
}
