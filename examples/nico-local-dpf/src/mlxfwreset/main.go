// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// mlxfwreset models firmware reset capability discovery. Configuration is
// applied immediately by the virtual firmware, so no reset is pending.
package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		log.Printf("mlxfwreset: %v", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "--version":
		if _, err := fmt.Fprintln(output, "mlxfwreset 1.0.0, mft 4.36.0-95"); err != nil {
			return fmt.Errorf("write mlxfwreset version: %w", err)
		}
		return nil
	case len(args) == 4 && args[0] == "-d" && args[1] != "" && args[2] == "s" && args[3] == "--json":
		if _, err := fmt.Fprintln(output, `{"reset_needed":false,"pending_nvconfig_parameters":[],"reasons":[]}`); err != nil {
			return fmt.Errorf("write mlxfwreset status: %w", err)
		}
		return nil
	case len(args) >= 4 && args[0] == "-d" && args[1] != "" && (args[2] == "reset" || args[2] == "-y"):
		return nil
	default:
		return errors.New("unsupported virtual firmware reset operation")
	}
}
