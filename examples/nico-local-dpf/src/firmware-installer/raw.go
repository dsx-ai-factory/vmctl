// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"time"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// A slow, progressing disk write must not restart from zero every five minutes.
// Cancellation closes an outstanding HTTP body; no background disk writer is
// started, so an attempt always ends before a retry can touch the target.
func progressContext(parent context.Context) (context.Context, func(), func()) {
	ctx, cancel := context.WithCancelCause(parent)
	timer := time.AfterFunc(imageStallTimeout, func() {
		cancel(&diagnostic.Error{
			Code: diagnostic.CodeTimeout, Summary: "DPU raw image transfer stalled",
			Fields: []diagnostic.Field{{Label: "inactivity limit", Value: imageStallTimeout.String()}},
			Cause:  context.DeadlineExceeded,
		})
	})
	return ctx, func() { timer.Reset(imageStallTimeout) }, func() { timer.Stop(); cancel(nil) }
}

func writeRawBFB(parent context.Context, target, url string) (result error) {
	ctx, progress, stop := progressContext(parent)
	defer stop()
	stream, err := openBFBStream(ctx, url)
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, stream.Close())
	}()
	if err := installermedia.WriteBFB(ctx, stream, target, progress); err != nil {
		return errors.Join(context.Cause(ctx), err)
	}
	return context.Cause(ctx)
}
