// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package virsh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// generationDaemon answers one power generation request with response, after
// checking that the shim sent exactly the request the daemon accepts.
func generationDaemon(t *testing.T, response powerResponse) (Dialer, chan error) {
	t.Helper()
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
		if request != (powerRequest{Version: 1, Operation: "power_generation"}) {
			returnErr = &unexpectedRequestError{request: request}
			return
		}
		returnErr = json.NewEncoder(serverConnection).Encode(response)
	}()
	return pipeDialer{connection: clientConnection}, serverErrors
}

func generation(value int64) *int64 { return &value }

func TestClientReadsThePowerGeneration(t *testing.T) {
	for _, test := range []struct {
		name     string
		response powerResponse
		want     string
		wantErr  string
	}{
		{name: "running target", response: powerResponse{Version: 1, PowerState: "on", PowerGeneration: generation(17)},
			want: `{"power_state":"on","power_generation":17}` + "\n"},
		{name: "target never powered", response: powerResponse{Version: 1, PowerState: "off", PowerGeneration: generation(0)},
			want: `{"power_state":"off","power_generation":0}` + "\n"},
		{name: "target in transition", response: powerResponse{Version: 1, PowerState: "unknown", PowerGeneration: generation(18)},
			want: `{"power_state":"unknown","power_generation":18}` + "\n"},
		{name: "daemon without the count", response: powerResponse{Error: "BMC power request contains unsupported boot selection fields"},
			wantErr: "BMC power request was rejected"},
		{name: "missing count", response: powerResponse{Version: 1, PowerState: "on"}, wantErr: "power generation is missing"},
		{name: "negative count", response: powerResponse{Version: 1, PowerState: "on", PowerGeneration: generation(-1)}, wantErr: "power generation is negative"},
		{name: "unknown version", response: powerResponse{Version: 2, PowerState: "on", PowerGeneration: generation(1)}, wantErr: "unsupported protocol version"},
		{name: "invalid power state", response: powerResponse{Version: 1, PowerState: "paused", PowerGeneration: generation(1)}, wantErr: "invalid physical power state"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dialer, serverErrors := generationDaemon(t, test.response)
			client := Client{Dialer: dialer, Deadline: time.Second}
			stdout, err := client.Run(t.Context(), []string{"--connect", "vm:///system", "power-generation", PowerTargetDomain})
			if serverErr := <-serverErrors; serverErr != nil {
				t.Fatal(serverErr)
			}
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) || stdout != "" {
					t.Fatalf("stdout %q error %v, want error containing %q", stdout, err, test.wantErr)
				}
				return
			}
			if err != nil || stdout != test.want {
				t.Fatalf("stdout %q error %v, want %q", stdout, err, test.want)
			}
		})
	}
}

func TestParsePowerGenerationCommands(t *testing.T) {
	read, err := parseCommand([]string{"power-generation", PowerTargetDomain})
	if err != nil || read.request != (powerRequest{Version: 1, Operation: "power_generation"}) || !read.renderGeneration || read.boardCommand != 0 {
		t.Fatalf("power-generation = %#v, %v", read, err)
	}
	cycle, err := parseCommand([]string{"--connect", "vm:///system", "board-full-power-cycle", "--power-generation", PowerTargetDomain})
	if err != nil || cycle.boardCommand != boardCycle || !cycle.reportGeneration {
		t.Fatalf("reporting cycle = %#v, %v", cycle, err)
	}
	plain, err := parseCommand([]string{"board-full-power-cycle", PowerTargetDomain})
	if err != nil || plain.boardCommand != boardCycle || plain.reportGeneration {
		t.Fatalf("plain cycle = %#v, %v", plain, err)
	}
	for _, arguments := range [][]string{
		{"power-generation", "chosen-by-guest"},
		{"power-generation", PowerTargetDomain, "extra"},
		{"board-full-power-cycle", "--power-generation", "chosen-by-guest"},
		{"board-prepare-host-reset", "--power-generation", PowerTargetDomain},
		{"board-full-power-cycle", PowerTargetDomain, "--power-generation"},
	} {
		if _, err := parseCommand(arguments); err == nil {
			t.Fatalf("%v was accepted", arguments)
		}
	}
}

// useBoardRunner replaces the board device for one test.
func useBoardRunner(t *testing.T, run func(context.Context, uint32) error) {
	t.Helper()
	previous := boardCommandRunner
	boardCommandRunner = run
	t.Cleanup(func() { boardCommandRunner = previous })
}

func TestBoardCycleReportsThePowerGenerationItEndedAt(t *testing.T) {
	var events []string
	useBoardRunner(t, func(_ context.Context, command uint32) error {
		if command != boardCycle {
			t.Errorf("board command = %d", command)
		}
		events = append(events, "cycle")
		return nil
	})
	dialer, serverErrors := generationDaemon(t, powerResponse{Version: 1, PowerState: "on", PowerGeneration: generation(23)})
	var warnings bytes.Buffer
	client := Client{Dialer: recordingDialer{Dialer: dialer, events: &events}, Deadline: time.Second, Warnings: &warnings}
	stdout, err := client.Run(t.Context(), []string{"board-full-power-cycle", "--power-generation", PowerTargetDomain})
	if serverErr := <-serverErrors; serverErr != nil {
		t.Fatal(serverErr)
	}
	if err != nil || stdout != `{"power_state":"on","power_generation":23}`+"\n" || warnings.Len() != 0 {
		t.Fatalf("stdout %q warnings %q error %v", stdout, warnings.String(), err)
	}
	// The count is read after the cycle ended, never before.
	if got := strings.Join(events, ","); got != "cycle,read" {
		t.Fatalf("order = %s, want the cycle and then the read", got)
	}
}

type recordingDialer struct {
	Dialer
	events *[]string
}

func (d recordingDialer) DialContext(ctx context.Context, cid, port uint32) (net.Conn, error) {
	*d.events = append(*d.events, "read")
	return d.Dialer.DialContext(ctx, cid, port)
}

type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, errors.New("standard error is closed") }

type refusingDialer struct{ dialed *int }

func (d refusingDialer) DialContext(context.Context, uint32, uint32) (net.Conn, error) {
	*d.dialed++
	return nil, errors.New("no daemon")
}

func TestBoardCycleReportLeavesTheCycleResultAlone(t *testing.T) {
	t.Run("a failed cycle is reported as before and reads nothing", func(t *testing.T) {
		failed := errors.New("board command 5 returned status 4")
		useBoardRunner(t, func(context.Context, uint32) error { return failed })
		dialed := 0
		var warnings bytes.Buffer
		client := Client{Dialer: refusingDialer{dialed: &dialed}, Deadline: time.Second, Warnings: &warnings}
		stdout, err := client.Run(t.Context(), []string{"board-full-power-cycle", "--power-generation", PowerTargetDomain})
		if !errors.Is(err, failed) || stdout != "" || dialed != 0 || warnings.Len() != 0 {
			t.Fatalf("stdout %q error %v dialed %d warnings %q", stdout, err, dialed, warnings.String())
		}
	})
	t.Run("a completed cycle succeeds without a report when the count cannot be read", func(t *testing.T) {
		useBoardRunner(t, func(context.Context, uint32) error { return nil })
		dialed := 0
		var warnings bytes.Buffer
		client := Client{Dialer: refusingDialer{dialed: &dialed}, Deadline: time.Second, Warnings: &warnings}
		stdout, err := client.Run(t.Context(), []string{"board-full-power-cycle", "--power-generation", PowerTargetDomain})
		if err != nil || stdout != "" || dialed != 1 {
			t.Fatalf("stdout %q error %v dialed %d", stdout, err, dialed)
		}
		if got := warnings.String(); !strings.HasPrefix(got, "vm-bmc-virsh: warning: board power command completed but the power generation could not be read\n") || !strings.Contains(got, "no daemon") {
			t.Fatalf("warning = %q", got)
		}
	})
	t.Run("a completed cycle still succeeds when the warning cannot be written", func(t *testing.T) {
		useBoardRunner(t, func(context.Context, uint32) error { return nil })
		dialed := 0
		client := Client{Dialer: refusingDialer{dialed: &dialed}, Deadline: time.Second, Warnings: closedWriter{}}
		stdout, err := client.Run(t.Context(), []string{"board-full-power-cycle", "--power-generation", PowerTargetDomain})
		if err != nil || stdout != "" || dialed != 1 {
			t.Fatalf("stdout %q error %v dialed %d", stdout, err, dialed)
		}
	})
	t.Run("the plain cycle never reads the count", func(t *testing.T) {
		useBoardRunner(t, func(context.Context, uint32) error { return nil })
		dialed := 0
		client := Client{Dialer: refusingDialer{dialed: &dialed}, Deadline: time.Second}
		stdout, err := client.Run(t.Context(), []string{"board-full-power-cycle", PowerTargetDomain})
		if err != nil || stdout != "" || dialed != 0 {
			t.Fatalf("stdout %q error %v dialed %d", stdout, err, dialed)
		}
	})
}
