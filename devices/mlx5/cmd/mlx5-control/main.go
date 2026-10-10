// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/guest"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			panic(errors.Join(err, writeErr))
		}
		os.Exit(1)
	}
}

func usage(cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Invalid mlx5 control arguments",
		Hint: "use 'mlx5-control query --bar CLIENT_RESOURCE1' or 'mlx5-control set-mode --bar CLIENT_RESOURCE1 --mode trusted-host|zero-trust --generation N'", Cause: cause}
}

func run(ctx context.Context, args []string, output io.Writer) (returnErr error) {
	if len(args) == 0 || (args[0] != "query" && args[0] != "set-mode") {
		return usage(nil)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	resource := flags.String("bar", "", "client PCI resource1 file")
	mode := flags.String("mode", "", "requested privilege mode")
	generation := flags.Uint64("generation", 0, "expected firmware-state generation")
	timeout := flags.Duration("timeout", 5*time.Second, "command deadline")
	if err := flags.Parse(args[1:]); err != nil {
		return usage(err)
	}
	if flags.NArg() != 0 || *resource == "" || *timeout <= 0 {
		return usage(nil)
	}
	request := control.Request{Operation: control.QueryMode}
	if args[0] == "set-mode" {
		request.Operation, request.Generation = control.SetMode, *generation
		switch *mode {
		case "trusted-host":
			request.Mode = control.TrustedHost
		case "zero-trust":
			request.Mode = control.ZeroTrust
		default:
			return usage(nil)
		}
		if *generation == 0 || *generation >= 1<<63-1 {
			return usage(nil)
		}
	} else if *generation != 0 || *mode != "" {
		return usage(nil)
	}
	var nonce [8]byte
	for request.ID == 0 {
		if _, err := rand.Read(nonce[:]); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot create device request identity", Cause: err}
		}
		request.ID = binary.LittleEndian.Uint64(nonce[:])
	}
	bar, err := guest.OpenBAR(*resource)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, bar.Close()) }()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	response, err := guest.Exchange(ctx, bar, request)
	if err != nil {
		return err
	}
	if response.Status != control.OK {
		return rejectedRequest(response)
	}
	if err := json.NewEncoder(output).Encode(struct {
		Mode       string `json:"mode"`
		Generation uint64 `json:"generation"`
	}{response.Mode.String(), response.Generation}); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Cannot write device control result", Cause: err}
	}
	return nil
}

func rejectedRequest(response control.Response) error {
	code, summary := diagnostic.CodeUnavailable, "Device rejected the control request"
	hint := "query the current state and use an authorized client with its current generation"
	if response.Status == control.Denied {
		hint = "set devices.<name>.parameters.privilege_mode and apply the stack to change privilege mode"
		code, summary = diagnostic.CodePermission, "Device configuration denies this operation"
	}
	if response.Status == control.Conflict {
		code, summary = diagnostic.CodeConflict, "Device configuration changed before this request"
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{
		{Label: "mode", Value: response.Mode.String()}, {Label: "generation", Value: fmt.Sprint(response.Generation)},
	}, Hint: hint}
}
