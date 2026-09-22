// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5

import (
	"errors"
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/profiling"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

// Attach the profiler to the existing lifecycle, including cleanup after a
// failed attach. VFs share their PF's lifetime and do not acquire extra owners.
func profilingLifecycle(s *native.Setup, start, closeDevice func() error, counters *statistics.Collection) error {
	var lease *profiling.Lease
	if err := s.OnClose(func() error {
		return errors.Join(lease.Close(), closeDevice())
	}); err != nil {
		return err
	}
	return s.OnAttach(func() error {
		var err error
		lease, err = profiling.Acquire()
		if err != nil {
			return err
		}
		if lease != nil {
			lease.Observe(s.Port(), counters)
			log.Printf("mlx5 pprof pid=%d port=%s url=%s", os.Getpid(), s.Port(), lease.URL())
		}
		return start()
	})
}

// Disabled profiling allocates no packet counters.
func profilingStatistics() *statistics.Collection {
	if os.Getenv("VM_MLX5_PPROF") != "1" {
		return nil
	}
	return &statistics.Collection{}
}
