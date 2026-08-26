// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"github.com/nvidia-dev/vmctl/internal/app"
)

func (c *CLI) stackApplicationService() app.StackService {
	return c.application.Stacks
}
