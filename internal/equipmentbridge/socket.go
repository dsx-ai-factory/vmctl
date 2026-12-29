// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package equipmentbridge

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/logging"
	"golang.org/x/sys/unix"
)

const (
	maxFrame   = 4096 // includes the terminating newline
	maxClients = 16
)

// Serialize changes to the socket namespace across vmctl processes. Lock
// the private directory only during bind and retirement, never while serving.
func lockSocketDirectory(path string) (*os.File, error) {
	fields := []diagnostic.Field{{Label: "socket path", Value: path}}
	dir, err := os.OpenFile(filepath.Dir(path), os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge socket directory cannot be opened", Fields: fields, Cause: err}
	}
	info, err := dir.Stat()
	if err != nil {
		return nil, diagnostic.WithRelated(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge socket directory cannot be inspected", Fields: fields, Cause: err}, dir.Close())
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode().Perm() != 0700 || int(stat.Uid) != os.Geteuid() {
		return nil, diagnostic.WithRelated(&diagnostic.Error{Code: diagnostic.CodePermission, Summary: "EquipmentBridge requires a private socket directory owned by the current user", Fields: fields, Hint: "choose a directory you own with mode 0700"}, dir.Close())
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) {
			return nil, diagnostic.WithRelated(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge cannot lock the socket directory", Fields: fields, Cause: err}, dir.Close())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func releaseSocketDirectory(dir *os.File) {
	// Closing this descriptor releases its flock.
	if err := dir.Close(); err != nil {
		logging.Warn(context.Background(), "EquipmentBridge socket directory close failed", "directory", dir.Name(), "error", err)
	}
}

func listen(path string) (*net.UnixListener, os.FileInfo, error) {
	fields := []diagnostic.Field{{Label: "socket path", Value: path}}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "EquipmentBridge requires a clean absolute socket path", Fields: fields}
	}
	dir, err := lockSocketDirectory(path)
	if err != nil {
		return nil, nil, err
	}
	defer releaseSocketDirectory(dir)
	// Bind directly. Never unlink an occupied path or take over a live server.
	l, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		return nil, nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge socket cannot be opened", Fields: fields, Cause: err}
	}
	// Closing a UnixListener normally unlinks its address unconditionally.
	// A later listener may already own that name when we close.
	l.SetUnlinkOnClose(false)
	node, err := os.Lstat(path)
	if err != nil || node.Mode()&os.ModeSocket == 0 {
		return nil, nil, diagnostic.WithRelated(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge socket cannot be verified", Fields: fields, Cause: err}, l.Close())
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, nil, diagnostic.WithRelated(&diagnostic.Error{Code: diagnostic.CodePermission, Summary: "EquipmentBridge socket cannot be protected", Fields: fields, Cause: err}, closeSocketLocked(l, node))
	}
	return l, node, nil
}

func closeSocket(l *net.UnixListener, node os.FileInfo) error {
	dir, err := lockSocketDirectory(l.Addr().String())
	if err != nil {
		return diagnostic.WithRelated(err, l.Close())
	}
	defer releaseSocketDirectory(dir)
	return closeSocketLocked(l, node)
}

func closeSocketLocked(l *net.UnixListener, node os.FileInfo) error {
	path := l.Addr().String()
	// Keep the listener open while comparing inodes. Close never touches path.
	if err := errors.Join(retireSocket(path, node), l.Close()); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge socket could not be closed", Fields: []diagnostic.Field{{Label: "socket path", Value: path}}, Cause: err}
	}
	return nil
}

func retireSocket(path string, node os.FileInfo) error {
	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !os.SameFile(node, current)) {
		return nil
	}
	if err != nil {
		return err
	}
	// vmctl handoffs use the directory lock. As a precaution against other
	// tools changing the path, verify the captured entry before removal.
	return detachSocket(path, node)
}

func detachSocket(path string, node os.FileInfo) error {
	tmp := filepath.Join(filepath.Dir(path), ".vmctl-closing-"+rand.Text())
	if err := unix.Renameat2(unix.AT_FDCWD, path, unix.AT_FDCWD, tmp, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	captured, err := os.Lstat(tmp)
	if err == nil && os.SameFile(node, captured) {
		return os.Remove(tmp)
	}
	if restoreErr := unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, path, unix.RENAME_NOREPLACE); restoreErr != nil {
		return errors.Join(err, &os.LinkError{Op: "restore", Old: tmp, New: path, Err: restoreErr})
	}
	return err
}

// Cancellation must interrupt blocked Accept, read and write calls. Join the
// callback before returning so a new server can safely bind the same path.
func closeOnCancel(ctx context.Context, closeFn func() error) func() {
	closeOnce := sync.OnceFunc(func() {
		if err := closeFn(); err != nil {
			logging.Warn(ctx, "EquipmentBridge socket cleanup failed", "error", err)
		}
	})
	stop := context.AfterFunc(ctx, closeOnce)
	return func() { stop(); closeOnce() }
}

func serve(ctx context.Context, path string, handle func(context.Context, []byte) response) error {
	l, node, err := listen(path)
	if err != nil {
		return err
	}
	var workers sync.WaitGroup
	defer workers.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer closeOnCancel(ctx, func() error { return closeSocket(l, node) })()
	slots := make(chan struct{}, maxClients)
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, net.ErrClosed) {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "EquipmentBridge listener reached the command deadline", Hint: "start a new EquipmentBridge command and client session", Cause: ctx.Err()}
				}
				return nil
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge cannot accept a connection", Cause: err}
		}
		select {
		case slots <- struct{}{}:
			workers.Go(func() {
				defer func() { <-slots }()
				defer closeOnCancel(ctx, conn.Close)()
				if err := session(ctx, conn, handle); err != nil && ctx.Err() == nil {
					logging.Warn(ctx, "EquipmentBridge session closed", "error", err)
				}
			})
		default:
			if err := conn.Close(); err != nil {
				logging.Warn(ctx, "EquipmentBridge could not close excess connection", "error", err)
			}
		}
	}
}

func checkPeer(conn *net.UnixConn, uid int) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge peer cannot be inspected", Cause: err}
	}
	var cred *unix.Ucred
	var peerErr error
	err = raw.Control(func(fd uintptr) {
		cred, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil || peerErr != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge peer cannot be inspected", Cause: errors.Join(err, peerErr)}
	}
	if cred == nil || int(cred.Uid) != uid {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "EquipmentBridge peer was denied", Fields: []diagnostic.Field{{Label: "expected user ID", Value: fmt.Sprint(uid)}}}
	}
	return nil
}

func session(ctx context.Context, conn *net.UnixConn, handle func(context.Context, []byte) response) error {
	if err := checkPeer(conn, os.Geteuid()); err != nil {
		return err
	}
	in, out := bufio.NewReaderSize(conn, maxFrame), json.NewEncoder(conn)
	for ctx.Err() == nil {
		frame, err := in.ReadSlice('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && len(frame) == 0 {
				return nil
			}
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "EquipmentBridge frame could not be read", Cause: err}
		}
		reply := handle(ctx, frame[:len(frame)-1])
		if err := conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge write deadline could not be set", Cause: err}
		}
		if err := out.Encode(reply); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge reply could not be sent", Cause: err}
		}
		if reply.stop {
			return nil
		}
	}
	return nil
}
