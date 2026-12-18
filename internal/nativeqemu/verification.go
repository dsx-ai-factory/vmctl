// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type verificationKey struct{}

type verification struct {
	mu      sync.Mutex
	digests map[unix.Stat_t]string
	before  int64
}

// WithVerification starts a fresh scope for one stack preflight or one VM
// launch. Never retain it on the backend or across separate starts. Each
// validation still reads the manifest and walks the complete inventory.
func WithVerification(ctx context.Context) context.Context {
	return verificationAt(ctx, time.Now())
}

func verificationAt(ctx context.Context, start time.Time) context.Context {
	// Keep the cutoff fixed for this entire operation. On filesystems with
	// coarse timestamps, two writes in the same tick can have identical
	// metadata. Never cache a file from the most recent two-second interval.
	return context.WithValue(ctx, verificationKey{}, &verification{
		digests: make(map[unix.Stat_t]string),
		before:  start.Add(-2 * time.Second).Unix(),
	})
}

func runtimeFileDigest(ctx context.Context, file *os.File) (string, error) {
	scope, _ := ctx.Value(verificationKey{}).(*verification)
	var stat unix.Stat_t
	if scope != nil {
		// Check the open file so a path replacement changes the identity.
		if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
			return "", &os.PathError{Op: "stat", Path: file.Name(), Err: err}
		}
		if stat.Ctim.Sec <= 0 || stat.Ctim.Sec >= scope.before || stat.Mtim.Sec >= scope.before {
			return hashRuntimeFile(file)
		}
		// Reading the file can itself change its access time.
		stat.Atim = unix.Timespec{}
		scope.mu.Lock()
		defer scope.mu.Unlock()
		if digest, ok := scope.digests[stat]; ok {
			return digest, nil
		}
	}
	digest, err := hashRuntimeFile(file)
	if err == nil && scope != nil {
		scope.digests[stat] = digest
	}
	return digest, err
}

func hashRuntimeFile(file *os.File) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
