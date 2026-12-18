// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package runtimearchive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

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

type stalledMirror struct{}

func (stalledMirror) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: stalledBody{r.Context()}, Request: r}, nil
}

type stalledBody struct{ ctx context.Context }

func (b stalledBody) Read([]byte) (int, error) {
	select {
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	case <-time.After(time.Hour):
		return 0, io.EOF
	}
}

func (stalledBody) Close() error { return nil }

func TestVMMLimitsStalledMirrorBody(t *testing.T) {
	original := http.DefaultTransport
	http.DefaultTransport = stalledMirror{}
	defer func() { http.DefaultTransport = original }()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		body, err := OpenMirror(t.Context(), "https://mirror.example/runtime.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		_, readErr := io.ReadAll(body)
		if err := body.Close(); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(readErr, context.DeadlineExceeded) || time.Since(start) != 30*time.Minute {
			t.Fatalf("stalled download ended after %v with %v", time.Since(start), readErr)
		}
	})
}

type redirectMirror struct {
	target   string
	requests int
}

func (m *redirectMirror) RoundTrip(r *http.Request) (*http.Response, error) {
	m.requests++
	response := &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}
	if m.requests == 1 {
		response.StatusCode = http.StatusFound
		response.Header = http.Header{"Location": {m.target}}
	}
	return response, nil
}

func TestVMMMirrorRedirectEffectivePort(t *testing.T) {
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	for _, tc := range []struct {
		source, target string
		allow          bool
	}{
		{"https://MIRROR.example", "https://mirror.example:443/archive", true},
		{"https://mirror.example:443", "https://mirror.example/archive", true},
		{"http://[::1]", "http://[::1]:80/archive", true},
		{"https://mirror.example", "https://mirror.example:8443/archive", false},
		{"https://mirror.example", "http://mirror.example:443/archive", false},
		{"https://mirror.example", "https://other.example:443/archive", false},
	} {
		mirror := &redirectMirror{target: tc.target}
		http.DefaultTransport = mirror
		body, err := OpenMirror(t.Context(), tc.source)
		if body != nil {
			if closeErr := body.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
		}
		if tc.allow {
			if err != nil || mirror.requests != 2 {
				t.Errorf("%s -> %s: expected redirect, got %d requests and %v", tc.source, tc.target, mirror.requests, err)
			}
		} else if !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || mirror.requests != 1 {
			t.Errorf("%s -> %s: expected refusal, got %d requests and %v", tc.source, tc.target, mirror.requests, err)
		}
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
