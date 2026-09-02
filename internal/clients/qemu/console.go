// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const serialLogName = "serial.log"
const serialSocketName = "console.sock"

// OpenSerial opens the managed guest serial log relative to a validated
// owner-only runtime directory. O_NOFOLLOW prevents replacement with a
// symbolic link between validation and open.
func (c *Live) OpenSerial(target Target) (io.ReadCloser, error) {
	directory, directoryPath, err := c.openExistingMachineRuntimeDirectory(target.ID, target.Runtime.Generation)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(directoryPath, serialLogName)
	fd, err := unix.Openat(int(directory.Fd()), serialLogName, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		primary := &PathError{Operation: PathOpenRuntimeArtifact, Artifact: "serial console log", Path: path, Cause: err}
		found, exists, typeErr := runtimePathTypeAt(int(directory.Fd()), serialLogName)
		if typeErr != nil {
			return nil, errors.Join(primary, runtimeValidationError(path, "serial console log type cannot be inspected", typeErr), directory.Close())
		}
		if exists && found != "regular file" {
			primary.Reason = "expected a regular file; found " + found
			primary.Cause = ErrUnsafeRuntimeDirectory
		}
		return nil, errors.Join(primary, directory.Close())
	}
	file := os.NewFile(uintptr(fd), path)
	if err := directory.Close(); err != nil {
		primary := &PathError{Operation: PathOpenRuntimeArtifact, Artifact: "serial console log", Path: path, Cause: err}
		return nil, errors.Join(primary, file.Close())
	}
	info, err := file.Stat()
	if err != nil {
		primary := &PathError{Operation: PathOpenRuntimeArtifact, Artifact: "serial console log", Path: path, Cause: err}
		return nil, errors.Join(primary, file.Close())
	}
	if !info.Mode().IsRegular() {
		primary := &PathError{
			Operation: PathOpenRuntimeArtifact, Artifact: "serial console log", Path: path,
			Reason: fmt.Sprintf("expected a regular file; found %s", fileType(info)), Cause: ErrUnsafeRuntimeDirectory,
		}
		return nil, errors.Join(primary, file.Close())
	}
	return file, nil
}

// ConnectSerial opens the managed two-way guest serial console after
// validating its owner-only runtime directory and socket type.
func (c *Live) ConnectSerial(ctx context.Context, target Target) (io.ReadWriteCloser, error) {
	directory, directoryPath, err := c.openExistingMachineRuntimeDirectory(target.ID, target.Runtime.Generation)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(directoryPath, serialSocketName)
	found, exists, typeErr := runtimePathTypeAt(int(directory.Fd()), serialSocketName)
	if typeErr != nil {
		primary := &PathError{Operation: PathOpenRuntimeArtifact, Artifact: "serial console socket", Path: path, Cause: typeErr}
		return nil, errors.Join(primary, directory.Close())
	}
	if !exists {
		primary := &PathError{Operation: PathOpenRuntimeArtifact, Artifact: "serial console socket", Path: path, Cause: os.ErrNotExist}
		return nil, errors.Join(primary, directory.Close())
	}
	if found != "socket" {
		primary := &PathError{
			Operation: PathOpenRuntimeArtifact, Artifact: "serial console socket", Path: path,
			Reason: fmt.Sprintf("expected a socket; found %s", found), Cause: ErrUnsafeRuntimeDirectory,
		}
		return nil, errors.Join(primary, directory.Close())
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		primary := &PathError{Operation: PathOpenRuntimeArtifact, Artifact: "serial console socket", Path: path, Cause: err}
		return nil, errors.Join(primary, directory.Close())
	}
	if err := directory.Close(); err != nil {
		primary := &PathError{Operation: PathOpenRuntimeArtifact, Artifact: "serial console socket", Path: path, Cause: err}
		return nil, errors.Join(primary, connection.Close())
	}
	return connection, nil
}

func fileType(info os.FileInfo) string {
	switch {
	case info.IsDir():
		return "directory"
	case info.Mode()&os.ModeSymlink != 0:
		return "symbolic link"
	case info.Mode()&os.ModeSocket != 0:
		return "socket"
	default:
		return "special file"
	}
}
