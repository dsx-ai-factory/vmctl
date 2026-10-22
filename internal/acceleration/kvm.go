// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package acceleration

import (
	"errors"
	"fmt"
	"os"
)

// ProbeKVM checks whether the current process can open the KVM device.
func ProbeKVM() (returnErr error) {
	device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open /dev/kvm: %w", err)
	}
	defer func() {
		if closeErr := device.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close /dev/kvm: %w", closeErr))
		}
	}()
	return nil
}
