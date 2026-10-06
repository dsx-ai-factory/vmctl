// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5

import (
	"errors"
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/profiling"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

// Attach the profiler to the existing lifecycle, including cleanup after a
// failed attach. VFs share their PF's lifetime and do not acquire extra owners.
func profilingLifecycle(s *native.Setup, start, closeDevice func() error, counters *statistics.Collection) error {
	if counters != nil {
		counters.Observe("logging", func() map[string]uint64 { return traceStatistics(s) })
	}
	var lease *profiling.Lease
	if err := s.OnClose(func() error {
		return errors.Join(lease.Close(), closeDevice(), closeTraceWriters(s))
	}); err != nil {
		return errors.Join(err, closeTraceWriters(s))
	}
	return s.OnAttach(func() error {
		var err error
		lease, err = profiling.Acquire(counters != nil)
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
func profilingStatistics(s *native.Setup) (*statistics.Collection, error) {
	value, configured := s.Parameter("profiling")
	enabled, err := resolveProfiling(value, configured)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, nil
	}
	return &statistics.Collection{}, nil
}

// Profiling is configured only through the shared device parameter.
func resolveProfiling(value string, configured bool) (bool, error) {
	if !configured {
		return false, nil
	}
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, &diagnostic.Error{Code: diagnostic.CodeInvalidInput,
			Summary: "mlx5 profiling setting is invalid",
			Hint:    "set parameters.profiling to true or false"}
	}
}
