// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

// Package mediapolicy configures BMC imports, independently of native-device uploads.
package mediapolicy

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

const Environment = "VM_VIRTUAL_MEDIA_POLICY"
const Schema = "vmctl-virtual-media/v1"
const MaximumBytes int64 = 8 << 30
const MaximumSeconds int64 = 1800
const maximumFileBytes = 4096

type Policy struct {
	Schema               string `json:"schema"`
	MaxUploadBytes       int64  `json:"max_upload_bytes"`
	ImportTimeoutSeconds int64  `json:"import_timeout_seconds"`
}

func Default() Policy                   { return Policy{Schema, 4 << 30, 30} }
func (p Policy) Timeout() time.Duration { return time.Duration(p.ImportTimeoutSeconds) * time.Second }

func invalid(summary string, fields []diagnostic.Field, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media policy " + summary, Fields: fields, Cause: cause}
}

func (p Policy) Validate() error {
	if p.Schema != Schema {
		return invalid("schema is not supported", []diagnostic.Field{{Label: "expected schema", Value: Schema}, {Label: "received schema", Value: fmt.Sprintf("%q", p.Schema)}}, nil)
	}
	if p.MaxUploadBytes < 1 || p.MaxUploadBytes > MaximumBytes {
		return invalid("upload limit is out of range", []diagnostic.Field{{Label: "expected bytes", Value: "1..8589934592"}, {Label: "received bytes", Value: fmt.Sprint(p.MaxUploadBytes)}}, nil)
	}
	if p.ImportTimeoutSeconds < 1 || p.ImportTimeoutSeconds > MaximumSeconds {
		return invalid("import timeout is out of range", []diagnostic.Field{{Label: "expected seconds", Value: "1..1800"}, {Label: "received seconds", Value: fmt.Sprint(p.ImportTimeoutSeconds)}}, nil)
	}
	return nil
}

// Decode rejects unknown, duplicate and missing fields, nulls and trailing data.
func Decode(data []byte) (Policy, error) {
	var p Policy
	if len(data) > maximumFileBytes {
		return p, invalid("document is too large", []diagnostic.Field{{Label: "maximum bytes", Value: "4096"}, {Label: "received bytes", Value: fmt.Sprint(len(data))}}, nil)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil {
		return p, invalid("document is invalid", nil, err)
	}
	if token != json.Delim('{') {
		return p, invalid("document must be an object", nil, nil)
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return p, invalid("document is invalid", nil, err)
		}
		key, ok := token.(string)
		if !ok {
			return p, invalid("field name must be a string", nil, nil)
		}
		field := []diagnostic.Field{{Label: "field", Value: fmt.Sprintf("%q", key)}}
		if seen[key] {
			return p, invalid("field is duplicated", field, nil)
		}
		seen[key] = true
		switch key {
		case "schema":
			err = d.Decode(&p.Schema)
		case "max_upload_bytes":
			err = d.Decode(&p.MaxUploadBytes)
		case "import_timeout_seconds":
			err = d.Decode(&p.ImportTimeoutSeconds)
		default:
			return p, invalid("field is not supported", field, nil)
		}
		if err != nil {
			return p, invalid("field is invalid", field, err)
		}
	}
	if _, err := d.Token(); err != nil {
		return p, invalid("document is invalid", nil, err)
	}
	for _, key := range []string{"schema", "max_upload_bytes", "import_timeout_seconds"} {
		if !seen[key] {
			return p, invalid("field is missing", []diagnostic.Field{{Label: "required field", Value: key}}, nil)
		}
	}
	var extra json.RawMessage
	if err := d.Decode(&extra); !errors.Is(err, io.EOF) {
		return p, invalid("document has trailing data", nil, err)
	}
	return p, p.Validate()
}

func readFile(path string) (data []byte, returnErr error) {
	failure := func(summary string, cause error) error {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC virtual media policy " + summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause}
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, failure("cannot be inspected", err)
	}
	if !info.Mode().IsRegular() {
		return nil, failure("must be a regular file", nil)
	}
	file, err := os.Open(path) // #nosec G304 -- the operator sets VM_VIRTUAL_MEDIA_POLICY in the service environment; a guest request never supplies it.
	if err != nil {
		return nil, failure("cannot be opened", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			returnErr = errors.Join(returnErr, failure("cannot be closed", err))
		}
	}()
	info, err = file.Stat()
	if err != nil {
		return nil, failure("cannot be inspected", err)
	}
	if !info.Mode().IsRegular() {
		return nil, failure("must be a regular file", nil)
	}
	data, err = io.ReadAll(io.LimitReader(file, maximumFileBytes+1))
	if err != nil {
		return nil, failure("cannot be read", err)
	}
	return data, nil
}

// Load reads startup configuration, never a guest request. The digest describes
// the exact bytes read so deployment tooling can check host and guest agreement.
func Load() (Policy, string, error) {
	p := Default()
	data, err := json.Marshal(p)
	if err != nil {
		return p, "", &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "default BMC virtual media policy cannot be encoded", Cause: err}
	}
	if path, set := os.LookupEnv(Environment); set {
		data, err = readFile(path)
		if err != nil {
			return p, "", err
		}
		p, err = Decode(data)
		if err != nil {
			return p, "", err
		}
	}
	return p, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (p Policy) Summary(digest string) string {
	return fmt.Sprintf("BMC virtual media policy: schema=%s max_upload_bytes=%d import_timeout_seconds=%d sha256=%s", p.Schema, p.MaxUploadBytes, p.ImportTimeoutSeconds, digest)
}
