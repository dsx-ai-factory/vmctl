// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package swtpm

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

func syncParent(path string) (result error) {
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, d.Close()) }()
	return d.Sync()
}

// StageClear records a request under the machine lifecycle claim.
func StageClear(dir string) (result error) {
	path := dir + ".clear-pending"
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, root.Close()) }()
	f, err := root.OpenFile(filepath.Base(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if f != nil {
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return syncParent(path)
}

// ApplyPendingClear runs with exclusive ownership of the offline TPM state.
func ApplyPendingClear(ctx context.Context, dir string) error {
	path := dir + ".clear-pending"
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := clearOffline(ctx, dir); err != nil {
		return fmt.Errorf("clear pending vTPM: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncParent(path)
}

func clearOffline(ctx context.Context, dir string) (result error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	parent := os.NewFile(uintptr(pair[0]), "TPM client")
	child := os.NewFile(uintptr(pair[1]), "TPM emulator")
	defer func() {
		if child != nil {
			result = errors.Join(result, child.Close())
		}
	}()
	conn, err := net.FileConn(parent)
	// FileConn duplicates the descriptor; release the original even on error.
	err = errors.Join(err, parent.Close())
	var cmd *exec.Cmd
	if conn != nil {
		defer func() {
			// Close the data socket before waiting, so chardev exits normally
			// even when AppArmor restricts signals to the emulator.
			result = errors.Join(result, conn.Close())
			if cmd != nil && cmd.Process != nil {
				result = errors.Join(result, cmd.Wait())
			}
		}()
	}
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	// Keep the state path out of swtpm's comma-separated option syntax.
	cmd = exec.CommandContext(ctx, "swtpm", "chardev", "--tpm2", "--fd", "3", "--tpmstate", "dir=.", "--flags", "not-need-init,startup-clear")
	cmd.Dir = dir
	cmd.ExtraFiles = []*os.File{child}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = child.Close()
	child = nil
	if err != nil {
		return err
	}
	// TPM2_Clear with TPM_RH_PLATFORM and an empty TPM_RS_PW authorization.
	clear := []byte{0x80, 2, 0, 0, 0, 27, 0, 0, 1, 0x26, 0x40, 0, 0, 0x0c, 0, 0, 0, 9, 0x40, 0, 0, 9, 0, 0, 0, 0, 0}
	if err := transaction(conn, clear); err != nil {
		return err
	}
	// TPM2_Shutdown(TPM_SU_CLEAR) completes before releasing the state lock.
	return transaction(conn, []byte{0x80, 1, 0, 0, 0, 12, 0, 0, 1, 0x45, 0, 0})
}

func transaction(conn net.Conn, command []byte) error {
	if _, err := conn.Write(command); err != nil {
		return err
	}
	var header [10]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[2:6])
	if size < 10 || size > 4096 {
		return fmt.Errorf("invalid TPM response size %d", size)
	}
	if code := binary.BigEndian.Uint32(header[6:]); code != 0 {
		return fmt.Errorf("TPM returned %#x", code)
	}
	_, err := io.CopyN(io.Discard, conn, int64(size)-10)
	return err
}
