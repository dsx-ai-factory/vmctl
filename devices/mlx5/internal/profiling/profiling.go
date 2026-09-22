// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package profiling owns the optional mlx5 profiler inside the QEMU process.
package profiling

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	httppprof "net/http/pprof"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

var shared struct {
	sync.Mutex
	server *server
	owners int
}

// Lease keeps the process's profiling listener alive for one live attachment.
// A nil lease represents disabled profiling and is safe to close.
type Lease struct {
	server *server
	once   sync.Once
	err    error
}

// Acquire starts no work unless VM_MLX5_PPROF=1. Call only from OnAttach,
// never during metadata generation. All attachments share this Go runtime.
func Acquire() (*Lease, error) {
	switch os.Getenv("VM_MLX5_PPROF") {
	case "", "0":
		return nil, nil
	case "1":
	default:
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput,
			Summary: "mlx5 profiling setting is invalid",
			Hint:    "set VM_MLX5_PPROF to 1 to enable profiling, or 0 to disable it"}
	}
	shared.Lock()
	defer shared.Unlock()
	if shared.server == nil {
		s, err := start()
		if err != nil {
			return nil, err
		}
		shared.server = s
	}
	shared.owners++
	return &Lease{server: shared.server}, nil
}

// URL is empty when profiling is disabled. The listener always uses loopback.
func (l *Lease) URL() string {
	if l == nil {
		return ""
	}
	return l.server.url
}

type observation struct {
	ID         uint64
	Attachment string                 `json:"attachment"`
	Counters   *statistics.Collection `json:"-"`
}

// Observe binds counters to the attachment's profiling lease. Different device
// instances may use the same port name; snapshots preserve separate entries.
func (l *Lease) Observe(attachment string, counters *statistics.Collection) {
	if l == nil || counters == nil {
		return
	}
	l.server.statsMu.Lock()
	defer l.server.statsMu.Unlock()
	if l.server.statistics == nil {
		l.server.statistics = make(map[*Lease]observation)
	}
	if existing, ok := l.server.statistics[l]; ok {
		l.server.statistics[l] = observation{existing.ID, attachment, counters}
	} else {
		l.server.nextObservation++
		l.server.statistics[l] = observation{l.server.nextObservation, attachment, counters}
	}
}

func (s *server) serveStatistics(w http.ResponseWriter, r *http.Request) {
	s.statsMu.Lock()
	entries := make([]observation, 0, len(s.statistics))
	for _, entry := range s.statistics {
		entries = append(entries, entry)
	}
	s.statsMu.Unlock()
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	type snapshot struct {
		ID         uint64                       `json:"id"`
		Attachment string                       `json:"attachment"`
		Groups     map[string]map[string]uint64 `json:"groups"`
	}
	result := make([]snapshot, 0, len(entries))
	for _, entry := range entries {
		result = append(result, snapshot{entry.ID, entry.Attachment, entry.Counters.Snapshot()})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(result); err != nil {
		log.Printf("warning: %v", failure("cannot write mlx5 statistics response", err))
	}
}

// Close releases one owner, cancels active captures on the final release, and
// waits for their sampling and SIGPROF cleanup before allowing another listener.
func (l *Lease) Close() error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		shared.Lock()
		defer shared.Unlock()
		l.server.statsMu.Lock()
		delete(l.server.statistics, l)
		l.server.statsMu.Unlock()
		shared.owners--
		if shared.owners == 0 {
			l.err = l.server.close()
			shared.server = nil
		}
	})
	return l.err
}

type server struct {
	http            *http.Server
	url             string
	cancel          context.CancelFunc
	done            chan struct{}
	capture         sync.Mutex
	statsMu         sync.Mutex
	statistics      map[*Lease]observation
	nextObservation uint64
}

func start() (*server, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, failure("cannot listen for mlx5 profiles", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &server{url: "http://" + listener.Addr().String(), cancel: cancel, done: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/mlx5/stats", s.serveStatistics)
	// Use an explicit mux. Do not expose cmdline, arbitrary handlers from the
	// default mux, or a remotely accessible listener inside the hypervisor.
	for _, name := range []string{"heap", "allocs", "goroutine", "threadcreate", "mutex", "block"} {
		mux.Handle("GET /debug/pprof/"+name, s.handler(name, httppprof.Handler(name)))
	}
	mux.Handle("GET /debug/pprof/profile", s.handler("profile", http.HandlerFunc(httppprof.Profile)))
	mux.Handle("GET /debug/pprof/trace", s.handler("trace", http.HandlerFunc(httppprof.Trace)))
	s.http = &http.Server{
		Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second,
		WriteTimeout: 65 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		defer close(s.done)
		if err := s.http.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// Profiling is optional: a failed listener must not stop forwarding.
			log.Printf("warning: %v", failure("mlx5 profiling listener stopped; device forwarding continues", err))
		}
	}()
	return s, nil
}

func (s *server) close() error {
	s.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.http.Shutdown(ctx)
	if err != nil {
		err = errors.Join(err, s.http.Close())
	}
	<-s.done
	// An interrupted CPU/trace/contended profile must release runtime-wide
	// sampling before the last attachment's close callback returns.
	s.capture.Lock()
	defer s.capture.Unlock()
	if err != nil {
		return failure("cannot stop mlx5 profiling listener", err)
	}
	return nil
}

func (s *server) handler(name string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		seconds := query.Get("seconds")
		maximum := 60
		switch name {
		case "profile", "mutex", "block":
			if seconds == "" {
				seconds = "30"
			}
		case "trace":
			maximum = 5
			if seconds == "" {
				seconds = "1"
			}
		}
		if seconds != "" {
			n, err := strconv.Atoi(seconds)
			if err != nil || n < 1 || n > maximum || len(query["seconds"]) > 1 {
				http.Error(w, (&diagnostic.Error{Code: diagnostic.CodeInvalidInput,
					Summary: "mlx5 profile duration is invalid",
					Hint:    "use one integer seconds value between 1 and " + strconv.Itoa(maximum)}).Error(), http.StatusBadRequest)
				return
			}
			query.Set("seconds", seconds)
			r.URL.RawQuery = query.Encode()
		}
		// Serialize captures so sampling settings, SIGPROF and comparisons do
		// not overlap. Snapshot reads can proceed while a capture is running.
		if seconds != "" {
			if !s.capture.TryLock() {
				http.Error(w, (&diagnostic.Error{Code: diagnostic.CodeConflict,
					Summary: "mlx5 profile capture is already running"}).Error(), http.StatusConflict)
				return
			}
			defer s.capture.Unlock()
		}
		if r.Context().Err() != nil {
			return
		}
		switch name {
		case "profile":
			// The device is c-shared code in QEMU, not a Go executable. Follow
			// runtime/pprof's SIGPROF contract only for the bounded CPU capture.
			ch := make(chan os.Signal, 1)
			signal.Notify(ch, syscall.SIGPROF)
			defer signal.Stop(ch)
		case "mutex":
			previous := runtime.SetMutexProfileFraction(5)
			defer runtime.SetMutexProfileFraction(previous)
		case "block":
			// mlx5 is the owner of block sampling in this shared Go runtime.
			runtime.SetBlockProfileRate(1_000_000)
			defer runtime.SetBlockProfileRate(0)
		}
		next.ServeHTTP(w, r)
	})
}

func failure(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}
