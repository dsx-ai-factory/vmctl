// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/nvidia-dev/vmctl/devices/rshim/bootmedia"
	"github.com/nvidia-dev/vmctl/devices/rshim/model"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const streamName = "boot-stream.bfb"
const mediaName = "boot-media.raw"

func (t Transport) boot(ctx context.Context, chip device.ChipBootController, session uint64) error {
	locked, ok := t.FS.(device.LockedFileSystem)
	if !ok {
		return failure("RShim boot requires its declared locking filesystem", fs.ErrPermission)
	}
	return locked.WithLock(ctx, "boot.lock", func() error { return t.bootLocked(ctx, chip, session) })
}

func (t Transport) removeStaging() error {
	var result error
	for _, name := range []string{streamName, mediaName, mediaName + ".kernel"} {
		if err := t.FS.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			result = errors.Join(result, failure("RShim boot staging cannot be removed", err))
		}
	}
	return result
}

func (t Transport) bootLocked(ctx context.Context, chip device.ChipBootController, session uint64) (result error) {
	if err := t.removeStaging(); err != nil {
		return err
	}
	defer func() { result = errors.Join(result, t.removeStaging()) }()
	stream, err := t.FS.OpenFile(streamName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return failure("RShim boot stream cannot be created", err)
	}
	defer func() {
		if err := stream.Close(); err != nil {
			result = errors.Join(result, failure("RShim boot stream cannot be closed", err))
		}
	}()
	size, err := receiveBoot(ctx, t.Board, session, stream)
	if err != nil {
		return err
	}
	if err := stream.Sync(); err != nil {
		return failure("RShim boot stream cannot be synchronized", err)
	}
	media, err := bootmedia.Build(ctx, t.FS, stream, size, mediaName)
	if err != nil {
		return err
	}
	// A reset or unexpected late input invalidates the prepared media before
	// the daemon may import it. No payload from an old session is replayed.
	var extra [1]uint64
	if n, err := t.Board.ReceiveBoot(session, extra[:]); err != nil {
		return err
	} else if n != 0 {
		return failure("RShim boot received data after the completed BFB", model.ErrAccess)
	}
	file, err := t.FS.OpenFile(mediaName, os.O_RDONLY, 0)
	if err != nil {
		return failure("RShim boot media cannot be opened", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			result = errors.Join(result, failure("RShim boot media cannot be closed", err))
		}
	}()
	return chip.BootMedia(ctx, media, file)
}

// receiveBoot drains only bounded chunks. The stock daemon restores mode 1
// when /dev/rshimN/boot closes. A valid BFB ends on an eight-byte boundary;
// incomplete headers/payloads remain errors in the subsequent full CRC pass.
// The idle limit bounds interrupted uploads without declaring them successful.
func receiveBoot(ctx context.Context, board *model.Board, session uint64, output io.Writer) (size int64, result error) {
	var words [model.BootWords]uint64
	var bytes [model.BootWords * 8]byte
	idle := time.NewTimer(2 * time.Minute)
	defer idle.Stop()
	// The daemon restores mode 1 before flushing a final partial word. Give
	// that word a bounded settling interval, then require full BFB framing and
	// CRC validation. A delayed or interrupted tail fails validation; idle alone
	// never establishes a valid BFB.
	var closing time.Time
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return size, err
		}
		n, err := board.ReceiveBoot(session, words[:])
		if err != nil {
			return size, err
		}
		if n > 0 {
			if size+int64(n*8) > bootmedia.MaxBFB {
				return size, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "RShim BFB exceeds the 2 GiB upload limit"}
			}
			for i, word := range words[:n] {
				binary.LittleEndian.PutUint64(bytes[i*8:], word)
			}
			written, err := output.Write(bytes[:n*8])
			if err == nil && written != n*8 {
				err = io.ErrShortWrite
			}
			if err != nil {
				return size, failure("RShim boot stream cannot be staged", err)
			}
			size += int64(written)
			closing = time.Time{}
			idle.Reset(2 * time.Minute)
			continue
		}
		mode, err := board.Read(model.BootControl, 8)
		if err != nil {
			return size, err
		}
		if mode == 1 {
			if closing.IsZero() {
				closing = time.Now()
			}
			if time.Since(closing) >= 100*time.Millisecond {
				return size, nil
			}
		} else if mode != 0 {
			return size, failure("RShim boot mode changed during upload", model.ErrUnsupported)
		}
		select {
		case <-ctx.Done():
			return size, ctx.Err()
		case <-idle.C:
			return size, failure("RShim boot upload timed out", context.DeadlineExceeded)
		case <-board.BootChanged():
		case <-tick.C:
		}
	}
}
