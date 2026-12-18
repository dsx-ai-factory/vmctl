// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package runtimearchive

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

func TestServerFailureHasStructuredStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	defer server.Close()
	_, err := Open(t.Context(), server.URL)
	want := "QEMU archive server rejected the download\n  HTTP status: 404"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v", err)
	}
}
func TestDownloadPreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Open(ctx, "http://127.0.0.1:1/runtime.tar.gz")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
}

func TestVMMAvoidsRequestsOutsideMirror(t *testing.T) {
	var upstreamRequests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamRequests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/archive", http.StatusTemporaryRedirect)
			return
		}
		http.Redirect(w, r, upstream.URL+"/archive?token=private", http.StatusFound)
	}))
	defer mirror.Close()
	_, err := OpenMirror(t.Context(), mirror.URL+"/start?token=secret")
	want := "QEMU archive server rejected the download\n  HTTP status: 302\n  hint: use the final archive URL because the mirror redirected to another host or scheme"
	if !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || err.Error() != want || upstreamRequests.Load() != 0 {
		t.Fatalf("redirect error = %v, upstream requests = %d", err, upstreamRequests.Load())
	}
}

func TestVMMMirrorRedirectLimit(t *testing.T) {
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop?token=private", http.StatusTemporaryRedirect)
	}))
	defer mirror.Close()
	_, err := OpenMirror(t.Context(), mirror.URL)
	want := "QEMU archive server rejected the download\n  HTTP status: 307\n  hint: use the final archive URL because the mirror redirected too many times"
	if !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || err.Error() != want {
		t.Fatalf("redirect limit error = %v", err)
	}
}

func TestVMMArchiveErrorsDoNotPrintCredentials(t *testing.T) {
	_, err := OpenMirror(t.Context(), "https://example.com/%GG?token=secret")
	var cause *url.Error
	if !errors.As(err, &cause) || err.Error() != "QEMU archive URL is invalid" {
		t.Fatalf("invalid mirror URL error = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = OpenMirror(ctx, "http://127.0.0.1:1/runtime?token=secret")
	want := "QEMU archive download cannot be started\n  hint: check the archive URL, network connection, and TLS settings"
	if !errors.Is(err, context.Canceled) || err.Error() != want {
		t.Fatalf("canceled download error = %v", err)
	}
}
