// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/hostcheck"
)

const readWriteAccess = 6 // R_OK | W_OK for access(2).

type Check struct {
	Name     string
	Required bool
	OK       bool
	Detail   string
}

type Inspector struct {
	Commands hostcheck.Client
	Stat     func(string) (os.FileInfo, error)
	Access   func(string, uint32) error
	GOOS     string
}

type ReadinessReport struct {
	Checks []Check
	Ready  bool
}

type ReadinessService struct {
	Inspector Inspector
}

func NewReadinessService() ReadinessService {
	return ReadinessService{Inspector: NewInspector()}
}

func (s ReadinessService) Inspect(ctx context.Context) (ReadinessReport, error) {
	if err := ctx.Err(); err != nil {
		return ReadinessReport{}, err
	}
	if s.Inspector.Commands == nil || s.Inspector.Stat == nil {
		return ReadinessReport{}, &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "host readiness inspection is unavailable",
			Fields: []diagnostic.Field{{Label: "problem", Value: "inspector dependencies are incomplete"}},
		}
	}
	checks, err := s.Inspector.Checks()
	if err != nil {
		return ReadinessReport{}, err
	}
	report := ReadinessReport{Checks: append([]Check(nil), checks...), Ready: Ready(checks)}
	if !report.Ready {
		return report, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "host is not ready",
			Fields: []diagnostic.Field{{Label: "required components", Value: "one or more checks shown above are missing"}},
			Hint:   "install the required components and run 'vm doctor' again",
		}
	}
	return report, nil
}

func NewInspector() Inspector {
	return Inspector{Commands: hostcheck.NewLive(), Stat: os.Stat, Access: syscall.Access, GOOS: runtime.GOOS}
}

func (i Inspector) Checks() ([]Check, error) {
	checks := []Check{{
		Name:     "linux",
		Required: true,
		OK:       i.GOOS == "linux",
		Detail:   fmt.Sprintf("host operating system is %s", i.GOOS),
	}}

	for _, device := range []struct {
		name, path string
		required   bool
	}{{"kvm", "/dev/kvm", false}, {"vsock", "/dev/vhost-vsock", true}} {
		check, err := i.device(device.name, device.path, device.required)
		if err != nil {
			return nil, err
		}
		checks = append(checks, check)
	}
	commands, err := i.Commands.Inspect()
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host command availability could not be inspected", Cause: err}
	}
	for _, command := range commands {
		detail := command.Path
		if !command.Available {
			detail = command.Executable + " not found on PATH"
		}
		checks = append(checks, Check{Name: command.Name, Required: command.Required, OK: command.Available, Detail: detail})
	}
	return checks, nil
}

func (i Inspector) device(name, path string, required bool) (Check, error) {
	_, err := i.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return Check{Name: name, Required: required, Detail: path + " is unavailable"}, nil
		}
		return Check{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host device could not be inspected", Fields: []diagnostic.Field{{Label: "device", Value: name}, {Label: "expected path", Value: path}}, Cause: err}
	}
	if i.Access != nil {
		if err := i.Access(path, readWriteAccess); err != nil {
			if errors.Is(err, os.ErrPermission) {
				return Check{Name: name, Required: required, Detail: path + " is not readable and writable by this user"}, nil
			}
			return Check{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host device access could not be inspected", Fields: []diagnostic.Field{{Label: "device", Value: name}, {Label: "expected path", Value: path}}, Cause: err}
		}
	}
	return Check{Name: name, Required: required, OK: true, Detail: path}, nil
}

func Ready(checks []Check) bool {
	for _, check := range checks {
		if check.Required && !check.OK {
			return false
		}
	}
	return true
}
