// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package mediapolicy

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecodePolicy(t *testing.T) {
	valid := `{"schema":"vmctl-virtual-media/v1","max_upload_bytes":8589934592,"import_timeout_seconds":180}`
	p, err := Decode([]byte(valid))
	if err != nil || p.MaxUploadBytes != 8<<30 || p.ImportTimeoutSeconds != 180 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, bad := range []string{"", `null`, `["vmctl-virtual-media/v1",8589934592,180]`, valid + `{}`, strings.Replace(valid, `180}`, `180,"schema":"vmctl-virtual-media/v1"}`, 1), strings.Replace(valid, `180}`, `180,"extra":true}`, 1), strings.Replace(valid, `8589934592`, `8589934593`, 1), strings.Replace(valid, `180}`, `0}`, 1), strings.Replace(valid, `180}`, `1801}`, 1), strings.Replace(valid, `180}`, `1.5}`, 1), strings.Replace(valid, `180}`, `"180"}`, 1), strings.Replace(valid, `8589934592`, `-1`, 1), strings.Replace(valid, `8589934592`, `9999999999999999999999999`, 1), strings.Replace(valid, `vmctl-virtual-media/v1`, `dsx-virtual-media/v2`, 1), `{"schema":"vmctl-virtual-media/v1"}`, valid + strings.Repeat(" ", 4096)} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Errorf("accepted invalid policy: %q", bad)
		}
	}
	for _, n := range []int64{1, MaximumBytes} {
		b := []byte(fmt.Sprintf(`{"schema":"vmctl-virtual-media/v1","max_upload_bytes":%d,"import_timeout_seconds":1800}`, n))
		if _, err := Decode(b); err != nil {
			t.Fatal(err)
		}
	}
}
func TestLoadPolicy(t *testing.T) {
	t.Setenv(Environment, filepath.Join(t.TempDir(), "missing"))
	if _, _, err := Load(); err == nil {
		t.Fatal("missing file accepted")
	}
	path := filepath.Join(t.TempDir(), "policy.json")
	data := []byte(`{"schema":"vmctl-virtual-media/v1","max_upload_bytes":4,"import_timeout_seconds":1}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(Environment, path)
	p, d, err := Load()
	if err != nil || p.MaxUploadBytes != 4 || len(d) != 64 {
		t.Fatalf("%+v %q %v", p, d, err)
	}
	t.Setenv(Environment, t.TempDir())
	if _, _, err := Load(); err == nil {
		t.Fatal("directory accepted")
	}
}

func TestPolicyDiagnostics(t *testing.T) {
	tests := []struct{ input, message string }{
		{`null`, "BMC virtual media policy document must be an object"},
		{`{}`, "BMC virtual media policy field is missing\n  required field: schema"},
		{`{"extra":true}`, "BMC virtual media policy field is not supported\n  field: \"extra\""},
		{`{"schema":"vmctl-virtual-media/v1","schema":"vmctl-virtual-media/v1"}`, "BMC virtual media policy field is duplicated\n  field: \"schema\""},
		{`{"schema":"unknown","max_upload_bytes":1,"import_timeout_seconds":1}`, "BMC virtual media policy schema is not supported\n  expected schema: vmctl-virtual-media/v1\n  received schema: \"unknown\""},
		{`{"schema":"vmctl-virtual-media/v1","max_upload_bytes":0,"import_timeout_seconds":1}`, "BMC virtual media policy upload limit is out of range\n  expected bytes: 1..8589934592\n  received bytes: 0"},
		{`{"schema":"vmctl-virtual-media/v1","max_upload_bytes":1,"import_timeout_seconds":1801}`, "BMC virtual media policy import timeout is out of range\n  expected seconds: 1..1800\n  received seconds: 1801"},
		{`{"schema":"vmctl-virtual-media/v1","max_upload_bytes":1,"import_timeout_seconds":1}{}`, "BMC virtual media policy document has trailing data"},
	}
	for _, test := range tests {
		_, err := Decode([]byte(test.input))
		if err == nil || err.Error() != test.message {
			t.Errorf("input %s: got %v, want %q", test.input, err, test.message)
		}
		if !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) {
			t.Errorf("input %s: lost invalid-input diagnostic: %v", test.input, err)
		}
	}
	for _, field := range []string{"schema", "max_upload_bytes", "import_timeout_seconds"} {
		values := map[string]any{"schema": Schema, "max_upload_bytes": 1, "import_timeout_seconds": 1}
		values[field] = nil
		data, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Decode(data); err == nil {
			t.Errorf("accepted null %s", field)
		}
	}
	_, err := Decode([]byte(`{"schema":`))
	if !errors.Is(err, io.EOF) {
		t.Fatalf("lost decoder cause: %v", err)
	}
}

func TestLoadPolicyDefaultsAndCause(t *testing.T) {
	t.Setenv(Environment, "")
	if err := os.Unsetenv(Environment); err != nil {
		t.Fatal(err)
	}
	p, digest, err := Load()
	data, marshalErr := json.Marshal(Default())
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if err != nil || p != Default() || digest != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("defaults: %+v %s %v", p, digest, err)
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	t.Setenv(Environment, missing)
	_, _, err = Load()
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "expected path: "+missing) {
		t.Fatalf("lost missing path/cause: %v", err)
	}
}
