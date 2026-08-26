// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const stateRegistryVersion = 1

type StateRegistry interface {
	Register(context.Context, string) error
	Directories() ([]string, error)
}

type FileStateRegistry struct {
	Path          string
	UserConfigDir func() (string, error)
	mu            sync.Mutex
}

type stateRegistryDocument struct {
	Version     int      `json:"version"`
	Directories []string `json:"directories"`
}

func NewFileStateRegistry() *FileStateRegistry {
	return &FileStateRegistry{UserConfigDir: os.UserConfigDir}
}

func (r *FileStateRegistry) Register(ctx context.Context, directory string) (returnErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	absolute, err := filepath.Abs(directory)
	if err != nil || !filepath.IsAbs(absolute) {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "daemon state directory is invalid", Fields: []diagnostic.Field{{Label: "received path", Value: directory}, {Label: "expected", Value: "an absolute path"}}, Cause: err}
	}
	directories, err := r.directories()
	if err != nil {
		return err
	}
	for _, saved := range directories {
		if saved == absolute {
			return nil
		}
	}
	directories = append(directories, filepath.Clean(absolute))
	sort.Strings(directories)
	payload, err := json.MarshalIndent(stateRegistryDocument{Version: stateRegistryVersion, Directories: directories}, "", "  ")
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "daemon state registry cannot be encoded", Cause: err}
	}
	payload = append(payload, '\n')
	path, err := r.path()
	if err != nil {
		return err
	}
	if err := action.Do(ctx, "create daemon state registry directory", func() error {
		return os.MkdirAll(filepath.Dir(path), 0o700)
	}); err != nil {
		return registryAccessError("daemon state registry directory cannot be created", path, err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".daemon-state-dirs-*")
	if err != nil {
		return registryAccessError("daemon state registry cannot be created", path, err)
	}
	temporaryPath := temporary.Name()
	committed := false
	defer func() {
		if !committed {
			removeErr := action.Do(context.WithoutCancel(ctx), "remove temporary daemon state registry", func() error {
				return os.Remove(temporaryPath)
			})
			if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				cleanup := registryAccessError("temporary daemon state registry cannot be removed", temporaryPath, removeErr)
				if returnErr == nil {
					returnErr = cleanup
				} else {
					returnErr = diagnostic.WithRelated(returnErr, cleanup)
				}
			}
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return errors.Join(registryAccessError("daemon state registry cannot be protected", path, err), temporary.Close())
	}
	if _, err := temporary.Write(payload); err != nil {
		return errors.Join(registryAccessError("daemon state registry cannot be written", path, err), temporary.Close())
	}
	if err := temporary.Sync(); err != nil {
		return errors.Join(registryAccessError("daemon state registry cannot be synchronized", path, err), temporary.Close())
	}
	if err := temporary.Close(); err != nil {
		return registryAccessError("daemon state registry cannot be closed", path, err)
	}
	if err := action.Do(ctx, "publish daemon state registry", func() error {
		return os.Rename(temporaryPath, path)
	}); err != nil {
		return registryAccessError("daemon state registry cannot be installed", path, err)
	}
	committed = true
	if err := action.Do(ctx, "sync daemon state registry", func() error {
		return syncParentDirectory(path)
	}); err != nil {
		return registryAccessError("daemon state registry cannot be synchronized", path, err)
	}
	return nil
}

func (r *FileStateRegistry) Directories() ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.directories()
}

func (r *FileStateRegistry) directories() ([]string, error) {
	path, err := r.path()
	if err != nil {
		return nil, err
	}
	payload, err := os.ReadFile(path) // #nosec G304 -- path resolves to the fixed per-user daemon registry file
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, registryAccessError("daemon state registry cannot be read", path, err)
	}
	var document stateRegistryDocument
	if err := json.Unmarshal(payload, &document); err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "daemon state registry is invalid", Fields: []diagnostic.Field{{Label: "source", Value: path}}, Hint: "remove the registry and run one vm command for each required state directory", Cause: err}
	}
	if document.Version != stateRegistryVersion {
		return nil, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "daemon state registry version does not match", Fields: []diagnostic.Field{{Label: "source", Value: path}}, Hint: "restart vm-daemon.service with the current vm executable"}
	}
	seen := make(map[string]struct{}, len(document.Directories))
	result := make([]string, 0, len(document.Directories))
	for _, directory := range document.Directories {
		if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "daemon state registry is invalid", Fields: []diagnostic.Field{{Label: "source", Value: path}, {Label: "invalid directory", Value: directory}}, Hint: "remove the registry and run one vm command for each required state directory"}
		}
		if _, duplicate := seen[directory]; duplicate {
			continue
		}
		seen[directory] = struct{}{}
		result = append(result, directory)
	}
	sort.Strings(result)
	return result, nil
}

func (r *FileStateRegistry) path() (string, error) {
	if r.Path != "" {
		if !filepath.IsAbs(r.Path) {
			return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "daemon state registry path is unsafe", Fields: []diagnostic.Field{{Label: "received path", Value: r.Path}, {Label: "expected", Value: "an absolute path"}}}
		}
		return filepath.Clean(r.Path), nil
	}
	configDir := r.UserConfigDir
	if configDir == nil {
		configDir = os.UserConfigDir
	}
	base, err := configDir()
	if err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "daemon state registry path cannot be determined", Cause: err}
	}
	if !filepath.IsAbs(base) {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "daemon state registry path is unsafe", Fields: []diagnostic.Field{{Label: "received path", Value: base}, {Label: "expected", Value: "an absolute user configuration directory"}}}
	}
	return filepath.Join(base, "vm", "daemon-state-dirs.json"), nil
}

func registryAccessError(summary, path string, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause}
}
