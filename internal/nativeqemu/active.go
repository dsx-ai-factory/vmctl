// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/vmm"
	"golang.org/x/sys/unix"
)

const activeFile = "vmm-active"

// ActiveBuildID reads one state directory's selection. Only an absent file
// means the default should be used. A damaged selection must fail closed.
func ActiveBuildID(stateDir string) (_ string, resultErr error) {
	dir, err := activeDirectory(stateDir, false)
	if err != nil || dir == nil {
		return "", err
	}
	defer func() { resultErr = closeActiveFile(dir, resultErr) }()
	path := filepath.Join(stateDir, activeFile)
	fd, err := unix.Openat(int(dir.Fd()), activeFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", activeError("active VMM selection cannot be opened", path, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { resultErr = closeActiveFile(file, resultErr) }()
	info, err := file.Stat()
	if err != nil {
		return "", activeError("active VMM selection cannot be inspected", path, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "active VMM selection must be an owner-only regular file",
			Fields: []diagnostic.Field{{Label: "selection file", Value: path}, {Label: "observed mode", Value: info.Mode().String()}},
			Hint:   "run 'vm vmm use default' to clear the selection"}
	}
	// A build ID is 64 bytes with an optional newline. Read one extra byte
	// so a valid prefix cannot disguise a longer, malformed selection.
	data, err := io.ReadAll(io.LimitReader(file, 66))
	if err != nil {
		return "", activeError("active VMM selection cannot be read", path, err)
	}
	id := strings.TrimSuffix(string(data), "\n")
	if err := vmm.ValidateBuildID(id); err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "active VMM selection is invalid",
			Fields: []diagnostic.Field{{Label: "selection file", Value: path}, {Label: "problem", Value: err.Error()}},
			Hint:   "run 'vm vmm use default' to clear the selection", Cause: err}
	}
	return id, nil
}

// SetActiveBuildID publishes an already verified selection. Empty clears it.
// Concurrent starts observe either the previous build or the new one.
func SetActiveBuildID(stateDir, id string) (resultErr error) {
	if id != "" {
		if err := vmm.ValidateBuildID(id); err != nil {
			return err
		}
	}
	dir, err := activeDirectory(stateDir, id != "")
	if err != nil || dir == nil {
		return err
	}
	defer func() { resultErr = closeActiveFile(dir, resultErr) }()
	path := filepath.Join(stateDir, activeFile)
	parent := int(dir.Fd())
	if id == "" {
		if err := unix.Unlinkat(parent, activeFile, 0); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return activeError("active VMM selection cannot be cleared", path, err)
		}
	} else if err := publishActiveID(parent, path, id); err != nil {
		return activeError("active VMM selection cannot be saved", path, err)
	}
	if err := dir.Sync(); err != nil {
		return activeError("active VMM selection directory cannot be synchronized", stateDir, err)
	}
	return nil
}

func publishActiveID(parent int, path, id string) (resultErr error) {
	name := ".vmm-active-" + rand.Text()
	fd, err := unix.Openat(parent, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if resultErr != nil {
			if err := unix.Unlinkat(parent, name, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
				resultErr = errors.Join(resultErr, err)
			}
		}
	}()
	file := os.NewFile(uintptr(fd), filepath.Join(filepath.Dir(path), name))
	if _, err = file.WriteString(id + "\n"); err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return unix.Renameat(parent, name, parent, activeFile)
}

// Walk the same absolute, symlink-free path required by the state store.
// Listing and clearing must not initialize an unused state directory.
func activeDirectory(stateDir string, create bool) (*os.File, error) {
	if !filepath.IsAbs(stateDir) {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "active VMM selection requires an absolute state directory",
			Fields: []diagnostic.Field{{Label: "received path", Value: stateDir}}}
	}
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open("/", flags, 0)
	if err != nil {
		return nil, activeError("VMM state directory cannot be opened", stateDir, err)
	}
	for _, part := range strings.Split(filepath.Clean(stateDir), "/") {
		if part == "" {
			continue
		}
		next, err := unix.Openat(fd, part, flags, 0)
		if create && errors.Is(err, os.ErrNotExist) {
			if err = unix.Mkdirat(fd, part, 0700); err == nil || errors.Is(err, os.ErrExist) {
				next, err = unix.Openat(fd, part, flags, 0)
			}
		}
		closeErr := unix.Close(fd)
		if !create && errors.Is(err, os.ErrNotExist) && closeErr == nil {
			return nil, nil
		}
		if err != nil || closeErr != nil {
			if err == nil {
				closeErr = errors.Join(closeErr, unix.Close(next))
			}
			return nil, activeError("VMM state directory cannot be opened", stateDir, errors.Join(err, closeErr))
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), stateDir), nil
}

func closeActiveFile(file *os.File, prior error) error {
	if err := file.Close(); err != nil {
		return errors.Join(prior, activeError("VMM selection file cannot be closed", file.Name(), err))
	}
	return prior
}

func activeError(summary, path string, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause}
}
