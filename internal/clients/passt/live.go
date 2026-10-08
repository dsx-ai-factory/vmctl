// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package passt adapts the passt executable and its per-VM user service.
package passt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

type Forward struct {
	Protocol      string `json:"protocol"`
	ListenAddress string `json:"listen_address"`
	HostPort      int    `json:"host_port"`
	GuestPort     int    `json:"guest_port"`
}

type Config struct {
	Unit     string
	Socket   string
	Forwards []Forward
}

type Client interface {
	Start(context.Context, Config) error
	Stop(context.Context, string) error
	Running(context.Context, string) (bool, error)
}

type Live struct {
	Run      func(context.Context, subprocess.Spec) error
	LookPath func(string) (string, error)
}

func NewLive() *Live { return &Live{Run: subprocess.Run, LookPath: exec.LookPath} }

func Arguments(config Config) ([]string, error) {
	// Preserve the established management subnet. Host DNS is discovered by
	// passt; DNS requests to the existing guest resolver are forwarded to it.
	args := []string{"--foreground", "--stderr", "--one-off", "--socket", config.Socket,
		"--pid", filepath.Join(filepath.Dir(config.Socket), "passt.pid"),
		"--address", "10.0.2.15", "--netmask", "24", "--gateway", "10.0.2.2", "--mtu", "1500",
		"--dns-forward", "10.0.2.3"}
	protocols := map[string]bool{}
	for _, f := range config.Forwards {
		if (f.Protocol != "tcp" && f.Protocol != "udp") || f.HostPort < 1 || f.HostPort > 65535 || f.GuestPort < 1 || f.GuestPort > 65535 {
			return nil, failure("validate passt port publication", config.Unit, fmt.Errorf("invalid endpoint %s:%d -> %d/%s", f.ListenAddress, f.HostPort, f.GuestPort, f.Protocol))
		}
		address := f.ListenAddress
		if address == "" {
			address = "127.0.0.1"
		}
		if _, err := netip.ParseAddr(address); err != nil {
			return nil, failure("validate passt listen address", config.Unit, err)
		}
		protocols[f.Protocol] = true
		args = append(args, "--"+f.Protocol+"-ports", fmt.Sprintf("%s/%d:%d", address, f.HostPort, f.GuestPort))
	}
	for _, protocol := range []string{"tcp", "udp"} {
		if !protocols[protocol] {
			args = append(args, "--"+protocol+"-ports", "none")
		}
	}
	return args, nil
}

func (c *Live) Start(ctx context.Context, config Config) error {
	path, err := c.LookPath("passt")
	if err != nil {
		return failure("locate passt", config.Unit, err)
	}
	args, err := Arguments(config)
	if err != nil {
		return err
	}
	launch := []string{"--user", "--quiet", "--collect", "--service-type=exec", "--unit=" + config.Unit,
		"--property=Restart=on-failure", "--property=RestartSec=1s", "--property=TimeoutStopSec=5s",
		"--property=UMask=0077", "--", path}
	launch = append(launch, args...)
	if err := c.Run(ctx, subprocess.Spec{Operation: "start passt service", Executable: "systemd-run", Arguments: launch, CaptureOutput: true}); err != nil {
		return failure("start passt service", config.Unit, err)
	}
	return nil
}

func (c *Live) Stop(ctx context.Context, unit string) error {
	var output bytes.Buffer
	if err := c.Run(ctx, subprocess.Spec{Operation: "inspect passt service", Executable: "systemctl", Arguments: []string{"--user", "show", unit, "--property=LoadState", "--value"}, Stdout: &output, CaptureOutput: true}); err != nil {
		return failure("inspect passt service", unit, err)
	}
	if strings.TrimSpace(output.String()) == "not-found" {
		return nil
	}
	if err := c.Run(ctx, subprocess.Spec{Operation: "stop passt service", Executable: "systemctl", Arguments: []string{"--user", "stop", unit}, CaptureOutput: true}); err != nil {
		return failure("stop passt service", unit, err)
	}
	return nil
}

func (c *Live) Running(ctx context.Context, unit string) (bool, error) {
	var output bytes.Buffer
	if err := c.Run(ctx, subprocess.Spec{Operation: "inspect passt service", Executable: "systemctl", Arguments: []string{"--user", "show", unit, "--property=ActiveState", "--value"}, Stdout: &output, CaptureOutput: true}); err != nil {
		return false, failure("inspect passt service", unit, err)
	}
	switch strings.TrimSpace(output.String()) {
	case "active", "activating", "reloading":
		return true, nil
	case "inactive", "failed", "deactivating":
		return false, nil
	default:
		return false, failure("inspect passt service", unit, fmt.Errorf("unexpected service state %q", strings.TrimSpace(output.String())))
	}
}

func failure(operation, unit string, cause error) error {
	code := diagnostic.CodeUnavailable
	switch {
	case errors.Is(cause, os.ErrPermission):
		code = diagnostic.CodePermission
	case errors.Is(cause, context.DeadlineExceeded):
		code = diagnostic.CodeTimeout
	case strings.HasPrefix(operation, "validate "):
		code = diagnostic.CodeInvalidInput
	}
	return &diagnostic.Error{Code: code, Summary: "external networking operation failed",
		Fields: []diagnostic.Field{{Label: "operation", Value: operation}, {Label: "service", Value: unit}},
		Hint:   "run 'sudo vm host setup --apply', then inspect the passt user service with 'journalctl --user'", Cause: cause}
}
