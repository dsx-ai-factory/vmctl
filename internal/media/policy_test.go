// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package media

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

type policyStore struct{ Store }

func TestBMCPolicyDoesNotRaiseNativeDeviceLimit(t *testing.T) {
	for _, custom := range []int64{0, 8 << 30} {
		for _, native := range []bool{false, true} {
			limit := int64(4 << 30)
			if custom != 0 && !native {
				limit = custom
			}
			for _, size := range []int64{(4 << 30) + 1, 4558815232, 8 << 30, (8 << 30) + 1} {
				called := false
				s := Service{BMCMaximumUploadBytes: custom, Store: policyStore{}, Now: time.Now, NewID: func() (string, error) { called = true; return "", errors.New("test stop") }}
				volume := domain.Volume{SizeBytes: size}
				if native {
					volume.OwnerDevice = &domain.DeviceMediaOwner{}
				}
				_, err := s.Import(context.Background(), volume, strings.NewReader(""))
				if err == nil || called != (size <= limit) || strings.Contains(err.Error(), "too large") != (size > limit) {
					t.Fatalf("custom=%d native=%v size=%d: %v", custom, native, size, err)
				}
			}
		}
	}
}
