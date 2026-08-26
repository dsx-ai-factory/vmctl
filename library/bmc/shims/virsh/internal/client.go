// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package virsh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	HostCID              uint32 = 2
	PowerPort            uint32 = 4051
	PowerTargetDomain           = "power-target"
	powerRequestTimeout         = 90 * time.Second
	maximumPowerResponse        = 4 << 10
)

type Dialer interface {
	DialContext(context.Context, uint32, uint32) (net.Conn, error)
}

type Client struct {
	Dialer   Dialer
	HostCID  uint32
	Port     uint32
	Deadline time.Duration
}

type powerRequest struct {
	Operation string `json:"operation"`
	Action    string `json:"action,omitempty"`
}

type powerResponse struct {
	PowerState string `json:"power_state,omitempty"`
	Error      string `json:"error,omitempty"`
}

type command struct {
	request     powerRequest
	renderState bool
}

func (c Client) Run(ctx context.Context, arguments []string) (stdout string, returnErr error) {
	command, err := parseCommand(arguments)
	if err != nil {
		return "", err
	}
	if c.Dialer == nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virsh shim is unavailable"}
	}
	hostCID := c.HostCID
	if hostCID == 0 {
		hostCID = HostCID
	}
	port := c.Port
	if port == 0 {
		port = PowerPort
	}
	deadline := c.Deadline
	if deadline <= 0 {
		deadline = powerRequestTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	connection, err := c.Dialer.DialContext(requestCtx, hostCID, port)
	if err != nil {
		return "", &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "BMC power socket cannot be connected",
			Fields: []diagnostic.Field{{Label: "host vsock endpoint", Value: fmt.Sprintf("%d:%d", hostCID, port)}}, Cause: err,
		}
	}
	defer func() {
		if closeErr := connection.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power socket cannot be closed", Cause: closeErr})
		}
	}()
	if err := connection.SetDeadline(time.Now().Add(deadline)); err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power socket deadline cannot be set", Cause: err}
	}
	if err := json.NewEncoder(connection).Encode(command.request); err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power request cannot be sent", Cause: err}
	}
	decoder := json.NewDecoder(io.LimitReader(connection, maximumPowerResponse+1))
	var response powerResponse
	if err := decoder.Decode(&response); err != nil {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power response cannot be read", Cause: err}
	}
	if decoder.InputOffset() > maximumPowerResponse {
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power response is too large"}
	}
	if response.Error != "" {
		return "", &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "BMC power request was rejected",
			Fields: []diagnostic.Field{{Label: "daemon response", Value: response.Error}},
		}
	}
	if !command.renderState {
		return "", nil
	}
	switch response.PowerState {
	case "on":
		return "running\n", nil
	case "off":
		return "shut off\n", nil
	default:
		return "", &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "BMC power response is invalid",
			Fields: []diagnostic.Field{{Label: "received power state", Value: response.PowerState}},
		}
	}
}

func parseCommand(arguments []string) (command, error) {
	remaining := append([]string(nil), arguments...)
	if len(remaining) >= 2 && (remaining[0] == "--connect" || remaining[0] == "-c") {
		if remaining[1] != "vm:///system" {
			return command{}, invalidArguments("connection URI must be vm:///system")
		}
		remaining = remaining[2:]
	}
	if len(remaining) != 2 {
		return command{}, invalidArguments("expected one power command and the bound domain")
	}
	if remaining[1] != PowerTargetDomain {
		return command{}, invalidArguments("domain must be " + PowerTargetDomain)
	}
	request := powerRequest{Operation: "apply"}
	switch remaining[0] {
	case "domstate":
		request.Operation = "state"
		return command{request: request, renderState: true}, nil
	case "start":
		request.Action = "On"
	case "shutdown":
		request.Action = "GracefulShutdown"
	case "destroy":
		request.Action = "ForceOff"
	case "reboot":
		request.Action = "GracefulRestart"
	case "reset":
		request.Action = "ForceRestart"
	default:
		return command{}, invalidArguments("unsupported command " + remaining[0])
	}
	return command{request: request}, nil
}

func invalidArguments(reason string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "BMC virsh command is invalid",
		Fields: []diagnostic.Field{{Label: "reason", Value: strings.TrimSpace(reason)}},
	}
}
