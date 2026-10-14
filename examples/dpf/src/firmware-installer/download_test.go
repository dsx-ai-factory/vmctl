// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestBFBStreamRejectsUnsafeResume(t *testing.T) {
	for _, tc := range []struct {
		name, header, value, reason string
		status                      int
	}{
		{name: "range ignored", status: 200, reason: "resumed download requires HTTP 206"},
		{name: "range rejected", status: 416, reason: "resumed download requires HTTP 206"},
		{name: "changed entity", header: "ETag", value: `"new"`, reason: "resumed download must retain the original strong ETag"},
		{name: "missing entity", header: "ETag", reason: "resumed download must retain the original strong ETag"},
		{name: "wrong offset", header: "Content-Range", value: "bytes 0-7/8", reason: "Content-Range must match the requested offset and original size"},
		{name: "changed size", header: "Content-Range", value: "bytes 4-8/9", reason: "Content-Range must match the requested offset and original size"},
		{name: "missing range", header: "Content-Range", reason: "Content-Range must match the requested offset and original size"},
		{name: "wrong length", header: "Content-Length", value: "3", reason: "Content-Length must match the remaining BFB bytes"},
		{name: "encoded response", header: "Content-Encoding", value: "gzip", reason: "HTTP content encoding must be identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Accept-Encoding") != "identity" {
					t.Errorf("Accept-Encoding=%q", r.Header.Get("Accept-Encoding"))
				}
				w.Header().Set("ETag", `"original"`)
				w.Header().Set("Content-Length", "8")
				if requests.Add(1) == 1 {
					if _, err := w.Write([]byte("abcd")); err != nil {
						t.Error(err)
					}
					return
				}
				if r.Header.Get("Range") != "bytes=4-" || r.Header.Get("If-Range") != `"original"` {
					t.Errorf("incorrect resume headers: %v", r.Header)
				}
				w.Header().Set("Content-Length", "4")
				w.Header().Set("Content-Range", "bytes 4-7/8")
				if tc.header != "" {
					w.Header().Set(tc.header, tc.value)
				}
				status := tc.status
				if status == 0 {
					status = http.StatusPartialContent
				}
				w.WriteHeader(status)
			}))
			defer server.Close()
			stream, err := openBFBStream(context.Background(), server.URL)
			if err != nil {
				t.Fatal(err)
			}
			got, readErr := io.ReadAll(stream)
			if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			var detail *diagnostic.Error
			if !errors.As(readErr, &detail) || detail.Code != diagnostic.CodeCorrupt || !errors.Is(readErr, io.ErrUnexpectedEOF) {
				t.Fatalf("lost protocol diagnostic or interrupted-read cause: %v", readErr)
			}
			if want := "DPU BFB response is unsafe\n  reason: " + tc.reason; detail.Error() != want {
				t.Fatalf("diagnostic=%q, want %q", detail.Error(), want)
			}
			if string(got) != "abcd" || requests.Load() != 2 {
				t.Fatalf("unsafe response consumed: bytes=%q requests=%d", got, requests.Load())
			}
		})
	}
}

func TestBFBStreamBoundsRetriesAndRequiresStrongETag(t *testing.T) {
	for _, tc := range []struct {
		name, etag, summary string
		requests            int32
	}{
		{"missing ETag", "", "DPU BFB resume requires a known size and strong ETag", 1},
		{"weak ETag", `W/"original"`, "DPU BFB resume requires a known size and strong ETag", 1},
		{"no progress", `"original"`, "DPU BFB download exhausted resumable retries", 1 + maxBFBResumes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", tc.etag)
				w.Header().Set("Content-Length", "8")
				if requests.Add(1) > 1 {
					w.Header().Set("Content-Range", "bytes 0-7/8")
					w.WriteHeader(http.StatusPartialContent)
				}
				// No body: each response breaks before any progress.
			}))
			defer server.Close()
			stream, err := openBFBStream(context.Background(), server.URL)
			if err != nil {
				t.Fatal(err)
			}
			_, readErr := io.ReadAll(stream)
			if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			want := tc.summary + "\n  system error: unexpected EOF"
			if readErr == nil || readErr.Error() != want || requests.Load() != tc.requests {
				t.Fatalf("requests=%d error=%v; want requests=%d error=%q", requests.Load(), readErr, tc.requests, want)
			}
		})
	}
}

type interruptedBFBBody struct {
	data     []byte
	closed   bool
	closeErr error
}

func (b *interruptedBFBBody) Read(p []byte) (int, error) {
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, io.ErrUnexpectedEOF
}

func (b *interruptedBFBBody) Close() error {
	b.closed = true
	return b.closeErr
}

func TestBFBStreamDeliversBytesReturnedWithErrorOnce(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Range") != "bytes=4-" {
			t.Errorf("Range=%q", r.Header.Get("Range"))
		}
		w.Header().Set("ETag", `"original"`)
		w.Header().Set("Content-Length", strconv.Itoa(len("efgh")))
		w.Header().Set("Content-Range", "bytes 4-7/8")
		w.WriteHeader(http.StatusPartialContent)
		if _, err := w.Write([]byte("efgh")); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	body := &interruptedBFBBody{data: []byte("abcd")}
	stream := &bfbStream{ctx: context.Background(), url: server.URL, body: body, size: 8, etag: `"original"`}
	got, readErr := io.ReadAll(stream)
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if readErr != nil || string(got) != "abcdefgh" || !body.closed || requests.Load() != 1 {
		t.Fatalf("bytes=%q error=%v closed=%t requests=%d", got, readErr, body.closed, requests.Load())
	}
}

func TestBFBStreamCancellationAndCloseFailureDoNotReconnect(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(strconv.FormatBool(cancel), func(t *testing.T) {
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			closeErr := errors.New("test close failure")
			body := &interruptedBFBBody{data: []byte("abcd"), closeErr: closeErr}
			stream := &bfbStream{ctx: ctx, url: "http://invalid.invalid", body: body, size: 8, etag: `"original"`}
			if n, err := stream.Read(make([]byte, 8)); n != 4 || err != nil {
				t.Fatalf("initial Read=%d,%v", n, err)
			}
			if cancel {
				stop()
			}
			_, readErr := stream.Read(make([]byte, 8))
			want := closeErr
			if cancel {
				want = context.Canceled
			}
			if !errors.Is(readErr, want) || stream.resumes != 0 {
				t.Fatalf("error=%v resumes=%d", readErr, stream.resumes)
			}
			if err := stream.Close(); err != nil && !errors.Is(err, closeErr) {
				t.Fatal(err)
			}
			if !body.closed {
				t.Fatal("interrupted body was not closed")
			}
		})
	}
}
