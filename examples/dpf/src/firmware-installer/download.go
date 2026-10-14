// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const maxBFBResumes = 3

// bfbStream resumes the encoded HTTP entity, below decompression and the disk hash.
// The decoder and writer stay alive; their buffered bytes must not be fetched
// again. No image is staged in memory or on another disk.
type bfbStream struct {
	ctx          context.Context
	url          string
	body         io.ReadCloser
	size, offset int64
	etag         string
	resumes      int
	pending      error
}

func openBFBStream(ctx context.Context, url string) (*bfbStream, error) {
	stream := &bfbStream{ctx: ctx, url: url}
	if err := stream.open(false); err != nil {
		return nil, err
	}
	return stream, nil
}

func (s *bfbStream) open(resume bool) (result error) {
	request, err := http.NewRequestWithContext(s.ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "DPU BFB request is invalid", Cause: err}
	}
	// Byte offsets must refer to the BFB, not HTTP's transparent compression.
	request.Header.Set("Accept-Encoding", "identity")
	if resume {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", s.offset))
		request.Header.Set("If-Range", s.etag)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU BFB download failed", Cause: errors.Join(context.Cause(s.ctx), err)}
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, closeBFBBody(response.Body))
		}
	}()
	if encoding := response.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return unsafeBFBResponse("HTTP content encoding must be identity")
	}
	if resume {
		if response.StatusCode != http.StatusPartialContent {
			return unsafeBFBResponse("resumed download requires HTTP 206")
		}
		if response.Header.Get("ETag") != s.etag {
			return unsafeBFBResponse("resumed download must retain the original strong ETag")
		}
		expected := fmt.Sprintf("bytes %d-%d/%d", s.offset, s.size-1, s.size)
		if response.Header.Get("Content-Range") != expected {
			return unsafeBFBResponse("Content-Range must match the requested offset and original size")
		}
		if response.ContentLength >= 0 && response.ContentLength != s.size-s.offset {
			return unsafeBFBResponse("Content-Length must match the remaining BFB bytes")
		}
	} else {
		if response.StatusCode != http.StatusOK {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU BFB download was rejected", Fields: []diagnostic.Field{{Label: "HTTP status", Value: strconv.Itoa(response.StatusCode)}}}
		}
		s.size, s.etag = response.ContentLength, response.Header.Get("ETag")
	}
	s.body = response.Body
	return nil
}

func (s *bfbStream) Read(buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	for {
		if err := context.Cause(s.ctx); err != nil {
			return 0, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU BFB download canceled", Cause: errors.Join(err, s.pending)}
		}
		if s.pending != nil {
			if err := s.resume(); err != nil {
				return 0, err
			}
		}
		n, err := s.body.Read(buffer)
		s.offset += int64(n)
		if err == nil || (errors.Is(err, io.EOF) && (s.size < 0 || s.offset == s.size)) {
			return n, err
		}
		s.pending = err
		// A Read can return bytes AND an error. Deliver those bytes exactly once,
		// then reconnect at the next Read without exposing EOF to the decoder.
		if n > 0 {
			return n, nil
		}
	}
}

func (s *bfbStream) resume() error {
	if s.resumes == maxBFBResumes {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU BFB download exhausted resumable retries", Cause: s.pending}
	}
	if s.size < 0 || len(s.etag) < 2 || !strings.HasPrefix(s.etag, `"`) || !strings.HasSuffix(s.etag, `"`) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU BFB resume requires a known size and strong ETag", Cause: s.pending}
	}
	if err := s.Close(); err != nil {
		return diagnostic.WithRelated(err, s.pending)
	}
	s.resumes++
	if err := s.open(true); err != nil {
		return diagnostic.WithRelated(err, s.pending)
	}
	log.Printf("warning: BFB read interrupted at byte %d of %d; resumed download (%d/%d): %v", s.offset, s.size, s.resumes, maxBFBResumes, s.pending)
	s.pending = nil
	return nil
}

func (s *bfbStream) Close() error {
	if s.body == nil {
		return nil
	}
	body := s.body
	s.body = nil
	return closeBFBBody(body)
}

func closeBFBBody(body io.ReadCloser) error {
	if err := body.Close(); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "DPU BFB response cannot be closed", Cause: err}
	}
	return nil
}

func unsafeBFBResponse(reason string) error {
	return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "DPU BFB response is unsafe", Fields: []diagnostic.Field{{Label: "reason", Value: reason}}}
}
