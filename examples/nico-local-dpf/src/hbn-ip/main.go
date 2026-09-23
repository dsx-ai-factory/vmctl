// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// hbn-ip adapts iproute2 discovery for real HBN running on modeled SF veths.
// It does not implement NVUE, routing, link state, statistics, or offload.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func failure(code diagnostic.Code, summary string, cause error) error {
	return &diagnostic.Error{Code: code, Summary: summary, Cause: cause}
}

// Index by a kernel alternative name: CNI renames/moves SFs and NVUE owns the
// mutable ifalias (interface description), so neither can identify hardware.
// The inventory alone cannot make an interface appear or make an unrelated veth
// with a reused name look like an SF.
func identities(state []hardwarestate.SF) (map[string]string, error) {
	aliases := make(map[string]string, len(state))
	parents := make(map[string]bool, len(state))
	for _, sf := range state {
		if sf.Key == "" || !strings.HasPrefix(sf.AuxDev, "mlx5_core.sf.") {
			return nil, failure(diagnostic.CodeInvalidInput, "Invalid modeled SF identity", nil)
		}
		number, err := strconv.Atoi(strings.TrimPrefix(sf.AuxDev, "mlx5_core.sf."))
		if err != nil {
			return nil, failure(diagnostic.CodeInvalidInput, "Invalid modeled SF identity", err)
		}
		if number < 0 {
			return nil, failure(diagnostic.CodeInvalidInput, "Invalid modeled SF identity", nil)
		}
		alias := hardwarestate.SFLinkIdentity(sf.Key)
		if _, exists := aliases[alias]; exists || parents[sf.AuxDev] {
			return nil, failure(diagnostic.CodeConflict, "Duplicate modeled SF identity", nil)
		}
		aliases[alias] = sf.AuxDev
		parents[sf.AuxDev] = true
	}
	return aliases, nil
}

func annotate(raw []byte, aliases map[string]string) ([]byte, error) {
	var links []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &links); err != nil {
		return nil, failure(diagnostic.CodeCorrupt, "Cannot decode iproute2 interface data", err)
	}
	changed := false
	for _, link := range links {
		if link["parentdev"] != nil || link["parentbus"] != nil || link["altnames"] == nil {
			continue // Never replace existing hardware metadata.
		}
		var names []string
		if err := json.Unmarshal(link["altnames"], &names); err != nil {
			return nil, failure(diagnostic.CodeCorrupt, "Cannot decode alternative interface names", err)
		}
		parent := ""
		for _, name := range names {
			if identity, declared := aliases[name]; declared {
				if parent != "" && parent != identity {
					return nil, failure(diagnostic.CodeConflict, "Interface has conflicting modeled SF identities", nil)
				}
				parent = identity
			}
		}
		if parent == "" || link["linkinfo"] == nil {
			continue
		}
		var info struct {
			Kind string `json:"info_kind"`
		}
		if err := json.Unmarshal(link["linkinfo"], &info); err != nil {
			return nil, failure(diagnostic.CodeCorrupt, "Cannot decode interface link kind", err)
		}
		if info.Kind != "veth" {
			continue
		}
		encoded, err := json.Marshal(parent)
		if err != nil {
			return nil, failure(diagnostic.CodeInternal, "Cannot encode modeled SF identity", err)
		}
		link["parentdev"] = encoded
		link["parentbus"] = json.RawMessage(`"auxiliary"`)
		changed = true
	}
	if !changed {
		return raw, nil
	}
	// RawMessage preserves large counters and unknown iproute2 fields exactly.
	result, err := json.Marshal(links)
	if err != nil {
		return nil, failure(diagnostic.CodeInternal, "Cannot encode interface discovery data", err)
	}
	return append(result, '\n'), nil
}

func interfaceQuery(args []string) bool {
	jsonMode := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-j", "-json":
			jsonMode = true
		case "-n", "-netns", "-f", "-family", "-rcvbuf", "-b", "-batch":
			i++ // A global option's value is not the object being queried.
		default:
			if strings.HasPrefix(args[i], "-") {
				continue
			}
			object := args[i]
			if !jsonMode || (object != "link" && object != "l" && object != "address" && object != "addr" && object != "a") {
				return false
			}
			if i+1 == len(args) {
				return true
			}
			switch args[i+1] {
			case "show", "list", "lst", "sh", "ls", "dev", "up", "master", "type":
				return true
			}
			return false
		}
	}
	return false
}

type runner func(args []string, stdin io.Reader, stdout, stderr io.Writer) error

func run(args []string, directory string, command runner, stdin io.Reader, stdout, stderr io.Writer) error {
	if !interfaceQuery(args) {
		return command(args, stdin, stdout, stderr)
	}
	var output bytes.Buffer
	if err := command(args, stdin, &output, stderr); err != nil {
		return err
	}
	path := filepath.Join(directory, "sfs.json")
	contents, err := os.ReadFile(path) // #nosec G304,G703 -- The privileged service environment selects the hardware-state directory and sfs.json is a fixed filename.
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable,
			Summary: "Cannot read the modeled SF inventory", Cause: err,
			Fields: []diagnostic.Field{{Label: "expected path", Value: path}},
			Hint:   "Mount the hardware owner's inventory directory into the HBN container."}
	}
	var state []hardwarestate.SF
	if err := json.Unmarshal(contents, &state); err != nil {
		return failure(diagnostic.CodeCorrupt, "Cannot decode the modeled SF inventory", err)
	}
	aliases, err := identities(state)
	if err != nil {
		return err
	}
	result, err := annotate(output.Bytes(), aliases)
	if err != nil {
		return err
	}
	if _, err := stdout.Write(result); err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot write interface discovery data", err)
	}
	return nil
}

func ipCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	// Absolute path prevents recursion when this adapter is first in PATH.
	command := exec.Command("/usr/sbin/ip", args...) // #nosec G204,G702 -- This CLI intentionally delegates the caller argv to the fixed ip executable without a shell.
	command.Stdin, command.Stdout, command.Stderr = stdin, stdout, stderr
	if err := command.Run(); err != nil {
		return failure(diagnostic.CodeUnavailable, "iproute2 command failed", err)
	}
	return nil
}

func main() {
	directory := os.Getenv("NICO_LOCAL_HARDWARE_STATE_DIR")
	if directory == "" {
		directory = hardwarestate.DefaultDirectory
	}
	if err := run(os.Args[1:], directory, ipCommand, os.Stdin, os.Stdout, os.Stderr); err != nil {
		var child *exec.ExitError
		if errors.As(err, &child) {
			// The real tool already rendered its diagnostic to inherited stderr.
			code := child.ExitCode()
			if code < 0 {
				code = 1
			}
			os.Exit(code)
		}
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			if _, fallbackErr := fmt.Fprintln(os.Stdout, "HBN discovery failed; stderr is unavailable:", writeErr); fallbackErr != nil {
				os.Exit(2)
			}
		}
		os.Exit(1)
	}
}
