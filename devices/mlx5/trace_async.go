// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package mlx5

import (
	"errors"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/asynclog"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
	"log"
	"sync"
)

var traceWriters sync.Map // *native.Setup -> []*asynclog.Writer; setup is serialized.
func closeTraceWriters(s *native.Setup) error {
	v, ok := traceWriters.LoadAndDelete(s)
	if !ok {
		return nil
	}
	var err error
	for _, w := range v.([]*asynclog.Writer) {
		err = errors.Join(err, w.Close())
	}
	return err
}
func registerTraceWriter(s *native.Setup, l *log.Logger) {
	w := l.Writer().(*asynclog.Writer)
	var writers []*asynclog.Writer
	if v, ok := traceWriters.Load(s); ok {
		writers = v.([]*asynclog.Writer)
	}
	traceWriters.Store(s, append(writers, w))
}
func traceStatistics(s *native.Setup) map[string]uint64 {
	result := map[string]uint64{}
	if v, ok := traceWriters.Load(s); ok {
		for _, w := range v.([]*asynclog.Writer) {
			for k, n := range w.Statistics() {
				result[k] += n
			}
		}
	}
	return result
}
