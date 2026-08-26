// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package virsh

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestParseCommandMapsSupportedVirshPowerCommands(t *testing.T) {
	tests := []struct {
		name        string
		verb        string
		operation   string
		action      string
		renderState bool
	}{
		{name: "state", verb: "domstate", operation: "state", renderState: true},
		{name: "start", verb: "start", operation: "apply", action: "On"},
		{name: "graceful shutdown", verb: "shutdown", operation: "apply", action: "GracefulShutdown"},
		{name: "force off", verb: "destroy", operation: "apply", action: "ForceOff"},
		{name: "graceful restart", verb: "reboot", operation: "apply", action: "GracefulRestart"},
		{name: "force restart", verb: "reset", operation: "apply", action: "ForceRestart"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseCommand([]string{"--connect", "vm:///system", test.verb, PowerTargetDomain})
			if err != nil {
				t.Fatal(err)
			}
			if got.request.Operation != test.operation || got.request.Action != test.action || got.renderState != test.renderState {
				t.Fatalf("command = %#v", got)
			}
		})
	}
}

func TestParseCommandRejectsUnboundedVirshCommandsAndTargets(t *testing.T) {
	tests := []struct {
		name      string
		arguments []string
	}{
		{name: "different URI", arguments: []string{"--connect", "qemu:///system", "reset", PowerTargetDomain}},
		{name: "different target", arguments: []string{"reset", "chosen-by-guest"}},
		{name: "arbitrary command", arguments: []string{"list", PowerTargetDomain}},
		{name: "boot override", arguments: []string{"dumpxml", "--inactive", PowerTargetDomain}},
		{name: "virtual media", arguments: []string{"domblklist", "--details", PowerTargetDomain}},
		{name: "pause", arguments: []string{"suspend", PowerTargetDomain}},
		{name: "extra argument", arguments: []string{"reset", PowerTargetDomain, "extra"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseCommand(test.arguments); err == nil {
				t.Fatal("invalid virsh command was accepted")
			}
		})
	}
}

type pipeDialer struct {
	connection net.Conn
}

func (d pipeDialer) DialContext(context.Context, uint32, uint32) (net.Conn, error) {
	return d.connection, nil
}

func TestClientTranslatesDaemonStateForBMCMock(t *testing.T) {
	clientConnection, serverConnection := net.Pipe()
	serverErrors := make(chan error, 1)
	go func() {
		var returnErr error
		defer func() { serverErrors <- errors.Join(returnErr, serverConnection.Close()) }()
		var request powerRequest
		if err := json.NewDecoder(serverConnection).Decode(&request); err != nil {
			returnErr = err
			return
		}
		if request.Operation != "state" || request.Action != "" {
			returnErr = &unexpectedRequestError{request: request}
			return
		}
		if err := json.NewEncoder(serverConnection).Encode(powerResponse{PowerState: "on"}); err != nil {
			returnErr = err
			return
		}
	}()
	client := Client{Dialer: pipeDialer{connection: clientConnection}, Deadline: time.Second}
	stdout, err := client.Run(t.Context(), []string{"--connect", "vm:///system", "domstate", PowerTargetDomain})
	if err != nil {
		t.Fatal(err)
	}
	if stdout != "running\n" {
		t.Fatalf("stdout = %q", stdout)
	}
	if err := <-serverErrors; err != nil {
		t.Fatal(err)
	}
}

func TestClientSendsMappedPowerAction(t *testing.T) {
	clientConnection, serverConnection := net.Pipe()
	serverErrors := make(chan error, 1)
	go func() {
		var returnErr error
		defer func() { serverErrors <- errors.Join(returnErr, serverConnection.Close()) }()
		var request powerRequest
		if err := json.NewDecoder(serverConnection).Decode(&request); err != nil {
			returnErr = err
			return
		}
		if request.Operation != "apply" || request.Action != "ForceRestart" {
			returnErr = &unexpectedRequestError{request: request}
			return
		}
		if err := json.NewEncoder(serverConnection).Encode(powerResponse{PowerState: "on"}); err != nil {
			returnErr = err
			return
		}
	}()
	client := Client{Dialer: pipeDialer{connection: clientConnection}, Deadline: time.Second}
	stdout, err := client.Run(t.Context(), []string{"reset", PowerTargetDomain})
	if err != nil {
		t.Fatal(err)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q", stdout)
	}
	if err := <-serverErrors; err != nil {
		t.Fatal(err)
	}
}

func TestClientReturnsBoundedDaemonRejection(t *testing.T) {
	clientConnection, serverConnection := net.Pipe()
	serverErrors := make(chan error, 1)
	go func() {
		var returnErr error
		defer func() { serverErrors <- errors.Join(returnErr, serverConnection.Close()) }()
		var request powerRequest
		if err := json.NewDecoder(serverConnection).Decode(&request); err != nil {
			returnErr = err
			return
		}
		if err := json.NewEncoder(serverConnection).Encode(powerResponse{Error: "BMC peer is not authorized to control a machine"}); err != nil {
			returnErr = err
			return
		}
	}()
	client := Client{Dialer: pipeDialer{connection: clientConnection}, Deadline: time.Second}
	_, err := client.Run(t.Context(), []string{"reset", PowerTargetDomain})
	if err == nil || !strings.Contains(err.Error(), "BMC peer is not authorized") {
		t.Fatalf("Run error = %v", err)
	}
	if err := <-serverErrors; err != nil {
		t.Fatal(err)
	}
}

type unexpectedRequestError struct {
	request powerRequest
}

func (e *unexpectedRequestError) Error() string {
	encoded, err := json.Marshal(e.request)
	if err != nil {
		return "unexpected request could not be encoded"
	}
	return "unexpected request: " + string(encoded)
}
