// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// ovs-ofctl gives native SFC flow bundles time to complete under ARM emulation.
package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const nativeOfctl = "/usr/local/libexec/nico-native-ovs-ofctl"

func main() {
	if err := run(os.Args[1:], os.Environ(), syscall.Exec); err != nil {
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			panic(errors.Join(err, writeErr))
		}
		os.Exit(1)
	}
}

func run(args, environment []string, execute func(string, []string, []string) error) error {
	argv := append([]string{"ovs-ofctl"}, args...)
	// Match only the native SFC invocation observed timing out. All flow data,
	// paths, other operations and caller-selected timeouts pass through intact.
	if len(args) == 6 && args[0] == "-t" && args[1] == "5" &&
		args[2] == "--bundle" && args[3] == "add-flows" && args[4] == "br-sfc" {
		argv[2] = "30"
	}
	// Replace this process so native output, signals and exit status are kept.
	if err := execute(nativeOfctl, argv, environment); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable,
			Summary: "Cannot start native OpenFlow client",
			Fields:  []diagnostic.Field{{Label: "expected executable", Value: nativeOfctl}}, Cause: err}
	}
	return nil
}
