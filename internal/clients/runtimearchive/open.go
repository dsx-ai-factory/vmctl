// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

// Package runtimearchive opens configured runtime archives without extracting them.
package runtimearchive

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

func Open(ctx context.Context, source string) (io.ReadCloser, error) {
	return open(ctx, source, false)
}

// OpenMirror keeps every request on the caller's selected mirror, including
// redirects. Host setup retains the default HTTP redirect policy through Open.
func OpenMirror(ctx context.Context, source string) (io.ReadCloser, error) {
	return open(ctx, source, true)
}

func open(ctx context.Context, source string, mirrorOnly bool) (io.ReadCloser, error) {
	parsed, err := url.Parse(source)
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "QEMU archive URL is invalid", Cause: err, CauseSensitive: true}
	}
	if parsed.Scheme == "file" && parsed.Host == "" && filepath.IsAbs(parsed.Path) {
		file, err := os.Open(parsed.Path)
		if err != nil {
			return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "QEMU archive cannot be opened", Fields: []diagnostic.Field{{Label: "expected path", Value: parsed.Path}}, Cause: err}
		}
		return file, nil
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "QEMU archive URL must use HTTPS, HTTP, or an absolute file URL"}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "QEMU archive request cannot be prepared", Cause: err, CauseSensitive: true}
	}
	client := http.DefaultClient
	var redirectHint string
	if mirrorOnly {
		// The installer holds the registry lock. Bound the whole transfer,
		// including redirects and response body reads after Do returns.
		client = &http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(next *http.Request, via []*http.Request) error {
			switch {
			case next.URL.Scheme != parsed.Scheme || !strings.EqualFold(next.URL.Hostname(), parsed.Hostname()) || mirrorPort(next.URL) != mirrorPort(parsed):
				redirectHint = "use the final archive URL because the mirror redirected to another host or scheme"
			case len(via) >= 10:
				redirectHint = "use the final archive URL because the mirror redirected too many times"
			default:
				return nil
			}
			return http.ErrUseLastResponse
		}}
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "QEMU archive download cannot be started",
			Hint: "check the archive URL, network connection, and TLS settings", Cause: err, CauseSensitive: true}
	}
	if response.StatusCode != http.StatusOK {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "QEMU archive server rejected the download",
			Fields: []diagnostic.Field{{Label: "HTTP status", Value: strconv.Itoa(response.StatusCode)}},
			Hint:   redirectHint, Cause: response.Body.Close()}
	}
	return response.Body, nil
}

// HTTP redirects can spell out a port that the original URL left implicit.
func mirrorPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}
