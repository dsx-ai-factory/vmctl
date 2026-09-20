// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// ovs-cni adapts modeled SF lifetime, port types and uplink MTU headroom around
// the unchanged CNI. Tenant-facing interfaces keep their requested MTU.
// It does not allocate devices or program forwarding.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// The binary installed from the ARM64 DPF v26.4.0 image, manifest
// sha256:162caeb599709a48bd847beadd9ea158b657158b64a7313ef9d9ea8862ead41e.
const upstreamSHA256 = "f6a3bb212ff263a0ce7e0b40f190a6767d8c70707c6c814812271fdaa994b455"

// Explicit lab accommodation for IPv4 VXLAN, not a claim about BlueField's
// hardware MTU accounting. The pinned CNI accepts args.cni.mtu only below 9216.
const uplinkHeadroom = 50
const maximumRequestedUplinkMTU = 9215 - uplinkHeadroom

type deviceProbe func(deviceID string) (bool, error)
type delegate func(input []byte, stdout, stderr io.Writer) error
type delegateFailure struct{ error }

func (e *delegateFailure) Unwrap() error { return e.error }

func failure(code diagnostic.Code, summary string, cause error) error {
	return &diagnostic.Error{Code: code, Summary: summary, Cause: cause}
}

func translate(command, ifName string, input []byte, modeled deviceProbe) ([]byte, error) {
	switch command {
	case "ADD", "CHECK":
	default:
		// In particular, DEL must reach upstream even after the modeled device
		// disappears. The pinned CmdDel uses its ADD cache (already translated
		// to system mode); re-probing hardware would prevent that cleanup.
		return input, nil
	}
	var request struct {
		Type          string `json:"type"`
		DeviceID      string `json:"deviceID"`
		InterfaceType string `json:"interface_type"`
		MTU           int    `json:"mtu"`
		Args          *struct {
			CNI *struct {
				MTU int `json:"mtu"`
			} `json:"cni"`
		} `json:"args"`
	}
	if err := json.Unmarshal(input, &request); err != nil {
		// Upstream owns malformed-request diagnostics. Forward the original
		// bytes so it handles this error through the normal CNI protocol.
		return input, nil
	}
	if request.Type != "ovs" || request.DeviceID == "" || (request.InterfaceType != "dpdk" && request.InterfaceType != "system") {
		return input, nil
	}
	isModeled, err := modeled(request.DeviceID)
	if err != nil {
		return nil, err
	}
	if !isModeled {
		return input, nil
	}
	if request.InterfaceType == "system" {
		return input, nil // Already adapted, but the SF still needs its lifetime pin.
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input, &fields); err != nil {
		return nil, failure(diagnostic.CodeInvalidInput, "Cannot decode CNI request fields", err)
	}
	fields["interface_type"] = json.RawMessage(`"system"`)
	if ifName == "p0_if" || ifName == "p1_if" {
		mtu, fromArgs := request.MTU, false
		// Match the shipped CmdAdd precedence, including its ignored zero and
		// out-of-range arguments. Never turn an ignored argument into an override.
		if request.Args != nil && request.Args.CNI != nil {
			if value := request.Args.CNI.MTU; value > 528 && value < 9216 {
				mtu, fromArgs = value, true
			}
		}
		if err := addUplinkHeadroom(fields, mtu, fromArgs); err != nil {
			return nil, err
		}
	}
	output, err := json.Marshal(fields)
	if err != nil {
		return nil, failure(diagnostic.CodeInternal, "Cannot encode adapted CNI request", err)
	}
	return output, nil
}

func addUplinkHeadroom(fields map[string]json.RawMessage, requested int, fromArgs bool) error {
	if requested <= 0 {
		return nil // Preserve unspecified MTU and leave invalid values to upstream.
	}
	if requested > maximumRequestedUplinkMTU {
		return failure(diagnostic.CodeInvalidInput, "Requested modeled uplink MTU exceeds 9165 bytes with 50-byte headroom", nil)
	}
	mtu := json.RawMessage(strconv.Itoa(requested + uplinkHeadroom))
	if !fromArgs {
		fields["mtu"] = mtu
		return nil
	}
	// Preserve every unrelated argument, including unknown fields and integers
	// too large for float64. Change only the selected MTU source.
	var args, cni map[string]json.RawMessage
	if err := json.Unmarshal(fields["args"], &args); err != nil {
		return failure(diagnostic.CodeInvalidInput, "Cannot decode CNI MTU arguments", err)
	}
	if err := json.Unmarshal(args["cni"], &cni); err != nil {
		return failure(diagnostic.CodeInvalidInput, "Cannot decode CNI MTU arguments", err)
	}
	cni["mtu"] = mtu
	encoded, err := json.Marshal(cni)
	if err != nil {
		return failure(diagnostic.CodeInternal, "Cannot encode CNI MTU arguments", err)
	}
	args["cni"] = encoded
	encoded, err = json.Marshal(args)
	if err != nil {
		return failure(diagnostic.CodeInternal, "Cannot encode CNI MTU arguments", err)
	}
	fields["args"] = encoded
	return nil
}

func run(command, ifName string, stdin io.Reader, stdout, stderr io.Writer, modeled deviceProbe, upstream delegate) error {
	input, err := io.ReadAll(stdin)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot read CNI request", err)
	}
	adapted, err := translate(command, ifName, input, modeled)
	if err != nil {
		return err
	}
	return upstream(adapted, stdout, stderr)
}

// Recognition uses the exposed hardware filesystem, not another example's
// private inventory. The bus must be the example's bind-mounted bus, the SF
// must exist, and the representor must be a real kernel veth. Its function
// endpoint may already be renamed/moved during CHECK. DEL bypasses discovery.
func modeledDevice(sysfsRoot, modelRoot, deviceID string, linkKind func(string) (string, error)) (bool, error) {
	const prefix = "mlx5_core.sf."
	if !strings.HasPrefix(deviceID, prefix) {
		return false, nil
	}
	number, err := strconv.ParseUint(strings.TrimPrefix(deviceID, prefix), 10, 32)
	if err != nil || deviceID != prefix+strconv.FormatUint(number, 10) {
		return false, nil // Unsupported IDs are still validated by upstream.
	}
	bus := filepath.Join(sysfsRoot, "bus", "auxiliary", "devices")
	actualBus, err := os.Stat(bus)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot inspect auxiliary bus", err)
	}
	exampleBus, err := os.Stat(filepath.Join(modelRoot, "auxiliary", "devices"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot inspect modeled auxiliary bus", err)
	}
	if !os.SameFile(actualBus, exampleBus) {
		return false, nil
	}
	sfNumber, err := os.ReadFile(filepath.Join(bus, deviceID, "sfnum")) // #nosec G304 -- deviceID is checked against a canonical numeric mlx5_core.sf identifier before joining the fixed attribute name.
	if errors.Is(err, os.ErrNotExist) {
		return false, nil // Do not invent missing devices; let upstream fail.
	}
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot inspect modeled SF", err)
	}
	if strings.TrimSpace(string(sfNumber)) != strconv.FormatUint(number, 10) {
		return false, failure(diagnostic.CodeCorrupt, "Modeled SF number does not match device ID", nil)
	}
	kind, err := linkKind("pf0sf" + strconv.FormatUint(number, 10))
	if err != nil {
		return false, err
	}
	return kind == "veth", nil
}

func kernelLinkKind(name string) (string, error) {
	command := exec.Command("/usr/sbin/ip", "-j", "-d", "link", "show", "dev", name) // #nosec G204 -- The interface name is generated from a parsed SF number and passed to the fixed ip command without a shell.
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return "", failure(diagnostic.CodeUnavailable, "Cannot inspect SF representor", err)
	}
	var links []struct {
		Info struct {
			Kind string `json:"info_kind"`
		} `json:"linkinfo"`
	}
	if err := json.Unmarshal(output, &links); err != nil {
		return "", failure(diagnostic.CodeCorrupt, "Cannot decode SF representor link data", err)
	}
	if len(links) != 1 {
		return "", failure(diagnostic.CodeCorrupt, "Expected exactly one SF representor", nil)
	}
	return links[0].Info.Kind, nil
}

func validateDelegate(path, digest, self string) error {
	if !filepath.IsAbs(path) {
		return failure(diagnostic.CodeInvalidInput, "CNI delegate must have an absolute path", nil)
	}
	contents, err := os.ReadFile(path) // #nosec G304,G703 -- The operator selects an absolute delegate path; its contents must match the pinned SHA-256 before execution.
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot read upstream CNI executable", err)
	}
	actual := sha256.Sum256(contents)
	if hex.EncodeToString(actual[:]) != digest {
		return failure(diagnostic.CodeConflict, "Upstream CNI executable does not match the pinned digest", nil)
	}
	info, err := os.Stat(path) // #nosec G703 -- The absolute operator-selected delegate has already passed its pinned SHA-256 check.
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot inspect upstream CNI executable", err)
	}
	selfInfo, err := os.Stat(self)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot inspect CNI adapter executable", err)
	}
	if os.SameFile(info, selfInfo) {
		return failure(diagnostic.CodeConflict, "CNI adapter cannot delegate to itself", nil)
	}
	return nil
}

func invoke(path string, args []string, input []byte, stdout, stderr io.Writer) error {
	command := exec.Command(path, args...) // #nosec G204,G702 -- execute validates the absolute delegate path and pinned SHA-256 before passing CNI arguments directly, without a shell.
	command.Stdin = bytes.NewReader(input)
	command.Stdout, command.Stderr = stdout, stderr
	if err := command.Run(); err != nil {
		return &delegateFailure{failure(diagnostic.CodeUnavailable, "Upstream CNI failed", err)}
	}
	return nil
}

func execute() error {
	path := os.Getenv("NICO_OVS_CNI_UPSTREAM")
	if path == "" {
		return failure(diagnostic.CodeInvalidInput, "Set NICO_OVS_CNI_UPSTREAM to the pinned upstream executable", nil)
	}
	self, err := os.Executable()
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot locate CNI adapter executable", err)
	}
	if err := validateDelegate(path, upstreamSHA256, self); err != nil {
		return err
	}
	return run(os.Getenv("CNI_COMMAND"), os.Getenv("CNI_IFNAME"), os.Stdin, os.Stdout, os.Stderr,
		func(id string) (bool, error) {
			return modeledDevice("/sys", "/run/nico-local-hardware-sysfs", id, kernelLinkKind)
		}, func(input []byte, stdout, stderr io.Writer) error {
			return invoke(path, os.Args[1:], input, stdout, stderr)
		})
}

func externalMain() {
	if err := execute(); err != nil {
		var upstream *delegateFailure
		var child *exec.ExitError
		if errors.As(err, &upstream) && errors.As(upstream, &child) {
			// Upstream already wrote the CNI result/error to stdout. Preserve it.
			code := child.ExitCode()
			if code < 1 {
				code = 1
			}
			os.Exit(code)
		}
		// CNI has a protocol-mandated JSON error on stdout, not a human CLI
		// diagnostic on stderr. Retain the structured diagnostic as details.
		if writeErr := json.NewEncoder(os.Stdout).Encode(struct {
			Version string `json:"cniVersion"`
			Code    int    `json:"code"`
			Message string `json:"msg"`
			Details string `json:"details"`
		}{"1.0.0", 100, "Modeled SF CNI adaptation failed", err.Error()}); writeErr != nil {
			if _, fallbackErr := fmt.Fprintln(os.Stderr, "Cannot write CNI error:", writeErr); fallbackErr != nil {
				os.Exit(2)
			}
		}
		os.Exit(1)
	}
}
