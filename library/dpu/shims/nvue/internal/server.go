// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvue

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	revisionID    = "1"
	revisionPath  = "/nvue_v1/revision/" + revisionID
	configuration = "/nvue_v1/?rev=" + revisionID
)

// Service owns the authenticated NVUE compatibility endpoint.
type Service struct {
	Config    Config
	Store     *Store
	Dataplane Dataplane
	Logger    *log.Logger

	mu      sync.Mutex
	pending map[string]any
	applied bool
}

// NewService creates a service backed by the configured state directory and OVS.
func NewService(config Config, logger *log.Logger, runner Runner) *Service {
	return &Service{
		Config:    config,
		Store:     NewStore(config.StateDir + "/state.json"),
		Dataplane: OVSDataplane{Config: config, Runner: runner},
		Logger:    logger,
		pending:   map[string]any{},
	}
}

// Run restores persisted state and serves NVUE requests until ctx is canceled.
func (s *Service) Run(ctx context.Context) error {
	serviceContext, cancelService := context.WithCancel(ctx)
	defer cancelService()
	projection, present, err := s.Store.Load()
	if err != nil {
		return err
	}
	if present {
		if err := s.Dataplane.Apply(serviceContext, projection); err != nil {
			return fmt.Errorf("restore applied dataplane projection: %w", err)
		}
	}

	listener, err := net.Listen("tcp", s.Config.ListenAddress)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.Config.ListenAddress, err)
	}
	readyFiles := []string{s.Config.ReadyFile, s.Config.BehavioralReadyFile}
	if err := writeReadyFiles(readyFiles); err != nil {
		closeErr := listener.Close()
		return errors.Join(
			fmt.Errorf("write ready file: %w", err),
			wrapOptionalError("close listener after readiness failure", closeErr),
		)
	}

	server := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	shutdownErrors := make(chan error, 1)
	go func() {
		<-serviceContext.Done()
		shutdownContext, cancel := newShutdownContext(serviceContext)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			shutdownErrors <- errors.Join(
				fmt.Errorf("shut down NVUE server: %w", err),
				wrapOptionalError("close NVUE server after shutdown failure", server.Close()),
			)
			return
		}
		shutdownErrors <- nil
	}()
	runErr := server.ServeTLS(listener, s.Config.TLSCertFile, s.Config.TLSKeyFile)
	cancelService()
	shutdownErr := <-shutdownErrors
	removeErr := removeReadyFiles(readyFiles)
	if errors.Is(runErr, http.ErrServerClosed) {
		runErr = nil
	}
	return errors.Join(runErr, shutdownErr, removeErr)
}

func newShutdownContext(serviceContext context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(serviceContext), 10*time.Second)
}

func wrapOptionalError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func writeReadyFiles(paths []string) error {
	for _, path := range paths {
		if err := writeAtomic(path, nil, 0o600); err != nil {
			return errors.Join(
				fmt.Errorf("write ready file %s: %w", path, err),
				removeReadyFiles(paths),
			)
		}
	}
	return nil
}

func removeReadyFiles(paths []string) error {
	var result error
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, fmt.Errorf("remove ready file %s: %w", path, err))
		}
	}
	return result
}

// Handler returns the authenticated NVUE HTTP handler.
func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(s.serveHTTP)
}

func (s *Service) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	target := request.URL.Path
	if request.URL.RawQuery != "" {
		target += "?" + request.URL.RawQuery
	}
	if !s.authorized(writer, request) {
		return
	}
	s.nvue(writer, request, target)
}

func (s *Service) authorized(writer http.ResponseWriter, request *http.Request) bool {
	username, password, ok := request.BasicAuth()
	if ok && subtle.ConstantTimeCompare([]byte(username), []byte(s.Config.NVUEUsername)) == 1 &&
		subtle.ConstantTimeCompare([]byte(password), []byte(s.Config.NVUEPassword)) == 1 {
		return true
	}
	s.writeJSON(writer, http.StatusUnauthorized, map[string]any{"error": "authentication required"})
	return false
}

func (s *Service) nvue(writer http.ResponseWriter, request *http.Request, target string) {
	switch request.Method {
	case http.MethodGet:
		s.nvueGet(writer, target)
	case http.MethodPost:
		s.nvuePost(writer, target)
	case http.MethodDelete:
		s.nvueDelete(writer, target)
	case http.MethodPatch:
		s.nvuePatch(writer, request, target)
	default:
		s.writeJSON(writer, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) nvueGet(writer http.ResponseWriter, target string) {
	if target == "/nvue_v1/system" {
		s.writeJSON(writer, http.StatusOK, map[string]any{"build": "HBN 3.2.0"})
		return
	}
	requestPath, _, _ := strings.Cut(target, "?")
	if requestPath == "/nvue_v1/vrf/default/router/bgp/neighbor" {
		// The behavioral dataplane represents both simulated fabric peers as
		// established. The real DPU agent uses these HBN interface names to
		// gate host state transitions after enrollment.
		s.writeJSON(writer, http.StatusOK, map[string]any{
			"p0_if": map[string]string{"state": "established"},
			"p1_if": map[string]string{"state": "established"},
		})
		return
	}
	if target != revisionPath {
		s.notFound(writer)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	status := "pending"
	if s.applied {
		status = "applied"
	}
	s.writeJSON(writer, http.StatusOK, map[string]any{"state": status})
}

func (s *Service) nvuePost(writer http.ResponseWriter, target string) {
	if target != "/nvue_v1/revision" {
		s.notFound(writer)
		return
	}
	s.mu.Lock()
	s.pending = map[string]any{}
	s.applied = false
	s.mu.Unlock()
	s.writeJSON(writer, http.StatusOK, map[string]any{revisionID: map[string]any{}})
}

func (s *Service) nvueDelete(writer http.ResponseWriter, target string) {
	if target != configuration {
		s.notFound(writer)
		return
	}
	s.mu.Lock()
	s.pending = map[string]any{}
	s.mu.Unlock()
	s.writeJSON(writer, http.StatusOK, map[string]any{})
}

func (s *Service) nvuePatch(writer http.ResponseWriter, request *http.Request, target string) {
	if target == configuration {
		config, err := readObject(request)
		if err != nil {
			s.writeJSON(writer, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		s.mu.Lock()
		s.pending = config
		s.mu.Unlock()
		s.writeJSON(writer, http.StatusOK, map[string]any{})
		return
	}
	if target != revisionPath {
		s.notFound(writer)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	projection, err := ExtractDataplane(s.pending)
	if err != nil {
		s.writeJSON(writer, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := s.Dataplane.Apply(request.Context(), projection); err != nil {
		s.writeJSON(writer, http.StatusInternalServerError, map[string]any{"error": "OVS reconciliation failed", "detail": err.Error()})
		return
	}
	if err := s.Store.Save(projection); err != nil {
		s.internalError(writer, err)
		return
	}
	s.applied = true
	s.writeJSON(writer, http.StatusOK, map[string]any{"state": "applied"})
}

func readObject(request *http.Request) (map[string]any, error) {
	decoder := json.NewDecoder(io.LimitReader(request.Body, 262145))
	decoder.UseNumber()
	var result map[string]any
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("request body is not valid JSON: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("request body contains trailing data")
	}
	if result == nil {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	return result, nil
}

func (s *Service) notFound(writer http.ResponseWriter) {
	s.writeJSON(writer, http.StatusNotFound, map[string]any{"error": "not found"})
}

func (s *Service) internalError(writer http.ResponseWriter, err error) {
	s.Logger.Printf("request failed: %v", err)
	s.writeJSON(writer, http.StatusInternalServerError, map[string]any{"error": "internal service error"})
}

func (s *Service) writeJSON(writer http.ResponseWriter, status int, body any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(body); err != nil {
		s.Logger.Printf("write HTTP response: %v", err)
	}
}
