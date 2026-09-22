// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package profiling

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func acquire(t *testing.T) *Lease {
	t.Helper()
	l, err := Acquire()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	return l
}

func TestDisabledAndInvalidConfiguration(t *testing.T) {
	for _, value := range []string{"", "0"} {
		t.Setenv("VM_MLX5_PPROF", value)
		l := acquire(t)
		if l != nil || l.URL() != "" || shared.server != nil {
			t.Fatal("disabled profiling created a listener")
		}
	}
	t.Setenv("VM_MLX5_PPROF", "bad-value-must-not-be-rendered")
	l, err := Acquire()
	want := "mlx5 profiling setting is invalid\n  hint: set VM_MLX5_PPROF to 1 to enable profiling, or 0 to disable it"
	if l != nil || !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || err.Error() != want {
		t.Fatalf("invalid configuration: lease=%v error=%v", l, err)
	}
}

func TestSharedAttachmentLifetime(t *testing.T) {
	t.Setenv("VM_MLX5_PPROF", "1")
	first, second := acquire(t), acquire(t)
	if first.URL() != second.URL() || !strings.HasPrefix(first.URL(), "http://127.0.0.1:") {
		t.Fatalf("attachments did not share a loopback listener: %s %s", first.URL(), second.URL())
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, name := range []string{"heap", "allocs", "goroutine", "threadcreate"} {
		response, err := client.Get(second.URL() + "/debug/pprof/" + name)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(response.Body)
		if err := errors.Join(readErr, response.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || len(data) < 2 || data[0] != 0x1f || data[1] != 0x8b {
			t.Fatalf("%s returned status %d, %d bytes", name, response.StatusCode, len(data))
		}
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	response, err := client.Get(second.URL() + "/debug/pprof/heap")
	if err == nil {
		if closeErr := response.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("final close retained listener")
	}
	third := acquire(t)
	if third.server == second.server {
		t.Fatal("reattach reused a closed server")
	}
}

func TestCaptureDurationAndSampling(t *testing.T) {
	s := &server{}
	for _, name := range []string{"profile", "heap", "allocs", "goroutine", "threadcreate", "mutex", "block", "trace"} {
		maximum := "60"
		if name == "trace" {
			maximum = "5"
		}
		for _, seconds := range []string{"0", "-1", "61", "999999999999999999999", "abc", "1&seconds=2"} {
			r := httptest.NewRequest(http.MethodGet, "/debug/pprof/"+name+"?seconds="+seconds, nil)
			w := httptest.NewRecorder()
			s.handler(name, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Fatal("invalid duration reached profiler")
			})).ServeHTTP(w, r)
			want := "mlx5 profile duration is invalid\n  hint: use one integer seconds value between 1 and " + maximum + "\n"
			if w.Code != http.StatusBadRequest || w.Body.String() != want {
				t.Fatalf("%s seconds=%q: status=%d body=%q", name, seconds, w.Code, w.Body.String())
			}
		}
	}
	previous := runtime.SetMutexProfileFraction(-1)
	r := httptest.NewRequest(http.MethodGet, "/debug/pprof/mutex", nil)
	s.handler("mutex", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime.SetMutexProfileFraction(-1) != 5 || r.URL.Query().Get("seconds") != "30" {
			t.Error("mutex sampling or default duration not enabled during capture")
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
	if runtime.SetMutexProfileFraction(-1) != previous {
		t.Fatal("mutex sampling outlived capture")
	}
}

func TestConcurrentCaptureAndCancellation(t *testing.T) {
	s := &server{}
	started, done := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	handler := s.handler("mutex", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	go func() {
		defer close(done)
		r := httptest.NewRequest(http.MethodGet, "/debug/pprof/mutex?seconds=30", nil).WithContext(ctx)
		handler.ServeHTTP(httptest.NewRecorder(), r)
	}()
	<-started
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/debug/pprof/profile?seconds=1", nil)
	s.handler("profile", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("concurrent capture reached profiler")
	})).ServeHTTP(w, r)
	if w.Code != http.StatusConflict || w.Body.String() != "mlx5 profile capture is already running\n" {
		t.Fatalf("concurrent capture: %d %q", w.Code, w.Body.String())
	}
	cancel()
	<-done
	if !s.capture.TryLock() {
		t.Fatal("canceled capture retained lock")
	}
	s.capture.Unlock()
}

func TestCloseCancelsActiveProfile(t *testing.T) {
	t.Setenv("VM_MLX5_PPROF", "1")
	l := acquire(t)
	done := make(chan error, 1)
	go func() {
		client := &http.Client{Timeout: 10 * time.Second}
		response, err := client.Get(l.URL() + "/debug/pprof/profile?seconds=60")
		if err != nil {
			done <- err
			return
		}
		_, readErr := io.Copy(io.Discard, response.Body)
		done <- errors.Join(readErr, response.Body.Close())
	}()
	deadline := time.Now().Add(5 * time.Second)
	for l.server.capture.TryLock() {
		l.server.capture.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("CPU capture did not start")
		}
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("close waited for the requested 60-second capture")
	}
}

func TestFailureKeepsCause(t *testing.T) {
	cause := errors.New("test listener error")
	err := failure("cannot listen for mlx5 profiles", cause)
	if !errors.Is(err, cause) || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || err.Error() != "cannot listen for mlx5 profiles\n  system error: test listener error" {
		t.Fatalf("listener error lost classification or cause: %v", err)
	}
}
