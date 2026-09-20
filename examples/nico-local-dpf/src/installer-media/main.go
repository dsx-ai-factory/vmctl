// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// installer-media packages the example's existing ARM installer UKI for BMC
// virtual media. It never launches a VM, mounts a filesystem or writes a device.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if _, printErr := fmt.Fprintln(os.Stderr, err); printErr != nil {
			panic(errors.Join(err, printErr))
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 4 && args[0] == "bfb" {
		return installermedia.CreateBFB(args[1], args[2], args[3])
	}
	if len(args) == 3 && args[0] == "template" {
		return installermedia.CreateTemplate(args[1], args[2])
	}
	if len(args) == 4 && args[0] == "prepare" {
		request, err := readRequest(args[2])
		if err != nil {
			return err
		}
		return installermedia.Prepare(args[1], args[3], request)
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "installer-media arguments are invalid",
		Hint: "use installer-media template INSTALLER_EFI OUTPUT, installer-media prepare TEMPLATE REQUEST_JSON OUTPUT, or installer-media bfb RAW_DISK INVENTORY_JSON OUTPUT",
	}
}

func readRequest(path string) (request installermedia.Request, result error) {
	file, err := os.Open(path) // #nosec G304,G703 -- The local packaging CLI explicitly selects its bounded JSON request input file.
	if err != nil {
		return request, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "installer request cannot be opened", Cause: err}
	}
	defer func() {
		if err := file.Close(); err != nil {
			result = errors.Join(result, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "installer request cannot be closed", Cause: err})
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(file, installermedia.MaxRequestBytes+1))
	if err != nil {
		return request, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "installer request cannot be read", Cause: err}
	}
	return installermedia.DecodeRequest(raw)
}
