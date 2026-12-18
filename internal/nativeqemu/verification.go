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

	"golang.org/x/sys/unix"
)

type verificationKey struct{}

type verification struct {
	mu      sync.Mutex
	digests map[unix.Stat_t]string
}

// WithVerification starts a fresh scope for one stack preflight or one VM
// launch. Never retain it on the backend or across separate starts. Each
// validation still reads the manifest and walks the complete inventory.
func WithVerification(ctx context.Context) context.Context {
	return context.WithValue(ctx, verificationKey{}, &verification{digests: make(map[unix.Stat_t]string)})
}

func runtimeFileDigest(ctx context.Context, file *os.File) (string, error) {
	scope, _ := ctx.Value(verificationKey{}).(*verification)
	var stat unix.Stat_t
	if scope != nil {
		// Check the opened file, not its path. A replaced file has a new
		// inode and an in-place write changes ctime even if mtime is restored.
		// Reading the file can itself change its access time.
		if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
			return "", &os.PathError{Op: "stat", Path: file.Name(), Err: err}
		}
		stat.Atim = unix.Timespec{}
		scope.mu.Lock()
		defer scope.mu.Unlock()
		if digest, ok := scope.digests[stat]; ok {
			return digest, nil
		}
	}
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if scope != nil {
		scope.digests[stat] = digest
	}
	return digest, nil
}
