// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"path/filepath"
)

func (c *CLI) stackCheckpoint(ctx context.Context, command string, args []string, options stackOptions) int {
	if len(args) != 1 || options.fileSet || command == "freeze" && options.bundleOutput == "" {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "stack checkpoint arguments are invalid", Hint: "use 'vm stack freeze <stack> --output <directory>' or 'vm stack restore <directory>'"})
	}
	service := c.stackApplicationService()
	path := options.bundleOutput
	if command == "restore" {
		path = args[0]
	}
	if !filepath.IsAbs(path) {
		dir, err := c.currentWorkingDirectory()
		if err != nil {
			return c.fail(err)
		}
		path = filepath.Join(dir, path)
	}
	var err error
	if command == "freeze" && service.Freeze != nil {
		err = service.Freeze(ctx, args[0], path)
	} else if command == "restore" && service.Restore != nil {
		err = service.Restore(ctx, path)
	} else {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stack checkpoint capability is unavailable"})
	}
	if err != nil {
		return c.fail(err)
	}
	c.printStdoutf("%s\n", path)
	return 0
}
