// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
)

type mediaStore struct {
	mu       sync.Mutex
	root     string
	template string
}

// DPF's configuration URL and exact content identify an operation. Persist its
// random ID inside the prepared medium so retries and proxy restarts reuse it.
func (m *mediaStore) prepare(selection dpfSelection, config []byte) (path string, result error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := sha256.Sum256([]byte(selection.bfbURL + "\x00" + selection.configURL + "\x00" + string(config)))
	name := hex.EncodeToString(key[:]) + ".img"
	output := filepath.Join(m.root, name)
	request := installermedia.Request{Version: 1, ID: strings.Repeat("0", 32), BFBURL: selection.bfbURL, BFCfg: string(config)}
	if err := request.Validate(); err != nil {
		return "", err
	}
	if _, err := os.Stat(output); err == nil {
		existing, found, err := installermedia.ReadRequest(output)
		if err != nil {
			return "", err
		}
		if !found || existing.BFBURL != request.BFBURL || existing.BFCfg != request.BFCfg {
			return "", errors.New("saved installer medium does not match its operation")
		}
		return provisioningPath + name, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect saved installer medium: %w", err)
	}
	if err := os.MkdirAll(m.root, 0700); err != nil {
		return "", fmt.Errorf("create installer media store: %w", err)
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fmt.Errorf("create installation identity: %w", err)
	}
	request.ID = hex.EncodeToString(id[:])
	staging, err := os.MkdirTemp(m.root, ".prepare-")
	if err != nil {
		return "", fmt.Errorf("stage installer medium: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(staging); err != nil {
			result = errors.Join(result, fmt.Errorf("remove installer staging directory: %w", err))
		}
	}()
	prepared := filepath.Join(staging, "media.img")
	if err := installermedia.Prepare(m.template, prepared, request); err != nil {
		return "", err
	}
	// Link publishes without overwriting any other completed preparation.
	if err := os.Link(prepared, output); err != nil {
		return "", fmt.Errorf("publish installer medium: %w", err)
	}
	if err := syncDirectory(m.root); err != nil {
		return "", err
	}
	return provisioningPath + name, nil
}

func (m *mediaStore) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	name := strings.TrimPrefix(request.URL.Path, provisioningPath)
	id := strings.TrimSuffix(name, ".img")
	if request.Method != http.MethodGet || !strings.HasPrefix(request.URL.Path, provisioningPath) ||
		request.URL.RawQuery != "" || len(id) != 64 || name != id+".img" || strings.ToLower(id) != id {
		http.NotFound(response, request)
		return
	}
	if _, err := hex.DecodeString(id); err != nil {
		http.NotFound(response, request)
		return
	}
	file, err := os.Open(filepath.Join(m.root, name)) // #nosec G304,G703 -- The filename is exactly 64 lowercase hex characters plus .img, validated above, under the private media store.
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("bmc-proxy: open installer medium: %v", err)
		}
		http.NotFound(response, request)
		return
	}
	defer func() {
		if err := file.Close(); err != nil {
			log.Printf("bmc-proxy: close installer medium: %v", err)
		}
	}()
	info, err := file.Stat()
	if err != nil {
		log.Printf("bmc-proxy: inspect installer medium: %v", err)
		http.Error(response, "media unavailable", 500)
		return
	}
	response.Header().Set("Content-Type", "application/octet-stream")
	response.Header().Set("Cache-Control", "no-store")
	http.ServeContent(response, request, name, info.ModTime(), file)
}

func (m *mediaStore) accepted() (string, error) {
	raw, err := os.ReadFile(filepath.Join(m.root, "accepted"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read installation acceptance: %w", err)
	}
	// An old empty acceptance file proves neither identity nor completion.
	id := strings.TrimSpace(string(raw))
	if err := (installermedia.Status{RequestID: id, Phase: "waiting"}).Validate(); err != nil {
		return "", err
	}
	return id, nil
}

func (m *mediaStore) markAccepted(id string) error {
	if err := (installermedia.Status{RequestID: id, Phase: "installing"}).Validate(); err != nil {
		return err
	}
	path := filepath.Join(m.root, "accepted.new")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600) // #nosec G304 -- The fixed acceptance filename is inside the root-owned private installer store.
	if err != nil {
		return fmt.Errorf("stage installation acceptance: %w", err)
	}
	_, writeErr := file.WriteString(id + "\n")
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("record installation acceptance: %w", err)
	}
	if err := os.Rename(path, filepath.Join(m.root, "accepted")); err != nil {
		return fmt.Errorf("publish installation acceptance: %w", err)
	}
	return syncDirectory(m.root)
}

func syncDirectory(path string) (result error) {
	directory, err := os.Open(path) // #nosec G304 -- The caller supplies the private installer-store directory for fsync, not an HTTP request path.
	if err != nil {
		return fmt.Errorf("open installer store for synchronization: %w", err)
	}
	defer func() {
		if err := directory.Close(); err != nil {
			result = errors.Join(result, fmt.Errorf("close installer store: %w", err))
		}
	}()
	if err := directory.Sync(); err != nil {
		return fmt.Errorf("synchronize installer store: %w", err)
	}
	return nil
}
