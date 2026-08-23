// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestQMPMonitorNegotiatesAndSendsCommand(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	monitor := qmpMonitor{dial: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil }}
	done := make(chan error, 1)
	go func() {
		var runErr error
		defer func() { done <- errors.Join(runErr, serverConn.Close()) }()
		writer := json.NewEncoder(serverConn)
		reader := json.NewDecoder(bufio.NewReader(serverConn))
		if err := writer.Encode(map[string]any{"QMP": map[string]any{"version": map[string]any{}}}); err != nil {
			runErr = err
			return
		}
		for _, want := range []string{"qmp_capabilities", "stop"} {
			var request map[string]string
			if err := reader.Decode(&request); err != nil {
				runErr = err
				return
			}
			if request["execute"] != want {
				runErr = fmt.Errorf("command = %q, want %q", request["execute"], want)
				return
			}
			if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
				runErr = err
				return
			}
		}
	}()
	if err := monitor.Execute(t.Context(), "ignored", "stop"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestQMPMonitorReportsPausedStatus(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	monitor := qmpMonitor{dial: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil }}
	done := make(chan error, 1)
	go func() {
		var runErr error
		defer func() { done <- errors.Join(runErr, serverConn.Close()) }()
		writer := json.NewEncoder(serverConn)
		reader := json.NewDecoder(bufio.NewReader(serverConn))
		if err := writer.Encode(map[string]any{"QMP": map[string]any{}}); err != nil {
			runErr = err
			return
		}
		for _, want := range []string{"qmp_capabilities", "query-status"} {
			var request map[string]any
			if err := reader.Decode(&request); err != nil {
				runErr = err
				return
			}
			if request["execute"] != want {
				runErr = fmt.Errorf("command = %q, want %q", request["execute"], want)
				return
			}
			response := map[string]any{}
			if want == "query-status" {
				response["status"] = "paused"
			}
			if err := writer.Encode(map[string]any{"return": response}); err != nil {
				runErr = err
				return
			}
		}
	}()
	state, err := monitor.Status(t.Context(), "ignored")
	if err != nil || state != RuntimePaused {
		t.Fatalf("Status() = %q, %v", state, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestQMPMonitorPassesTapDescriptorAndAddsNIC(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "qmp.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	}()
	done := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.AcceptUnix()
		if acceptErr != nil {
			done <- acceptErr
			return
		}
		var runErr error
		defer func() { done <- errors.Join(runErr, conn.Close()) }()
		writer := json.NewEncoder(conn)
		if err := writer.Encode(map[string]any{"QMP": map[string]any{}}); err != nil {
			runErr = err
			return
		}
		reader := json.NewDecoder(bufio.NewReader(conn))
		var capabilities map[string]any
		if err := reader.Decode(&capabilities); err != nil {
			runErr = err
			return
		}
		if capabilities["execute"] != "qmp_capabilities" {
			runErr = fmt.Errorf("capabilities request = %#v", capabilities)
			return
		}
		if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
			runErr = err
			return
		}
		payload := make([]byte, 4096)
		control := make([]byte, syscall.CmsgSpace(4))
		count, controlCount, _, _, err := conn.ReadMsgUnix(payload, control)
		if err != nil {
			runErr = err
			return
		}
		var getfd struct {
			Execute   string            `json:"execute"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(payload[:count], &getfd); err != nil {
			runErr = err
			return
		}
		messages, err := syscall.ParseSocketControlMessage(control[:controlCount])
		if err != nil || len(messages) != 1 {
			runErr = fmt.Errorf("descriptor control messages = %d, %v", len(messages), err)
			return
		}
		rights, err := syscall.ParseUnixRights(&messages[0])
		if err != nil || len(rights) != 1 {
			runErr = fmt.Errorf("received descriptors = %v, %v", rights, err)
			return
		}
		if err := syscall.Close(rights[0]); err != nil {
			runErr = err
			return
		}
		if getfd.Execute != "getfd" || getfd.Arguments["fdname"] != "nic-tap-3" {
			runErr = fmt.Errorf("getfd request = %#v", getfd)
			return
		}
		if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
			runErr = err
			return
		}
		reader = json.NewDecoder(bufio.NewReader(conn))
		for _, want := range []string{"netdev_add", "device_add"} {
			var request struct {
				Execute   string         `json:"execute"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := reader.Decode(&request); err != nil {
				runErr = err
				return
			}
			if request.Execute != want {
				runErr = fmt.Errorf("command = %q, want %q", request.Execute, want)
				return
			}
			if want == "netdev_add" && (request.Arguments["id"] != "nic-netdev-3" || request.Arguments["fd"] != "nic-tap-3") {
				runErr = fmt.Errorf("netdev arguments = %#v", request.Arguments)
				return
			}
			if want == "device_add" && (request.Arguments["id"] != "nic-device-3" || request.Arguments["bus"] != "nic-slot-3" || request.Arguments["mac"] != "02:00:00:00:00:03") {
				runErr = fmt.Errorf("device arguments = %#v", request.Arguments)
				return
			}
			if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
				runErr = err
				return
			}
		}
	}()
	tap, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tap.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	monitor := newMonitor()
	if err := monitor.AttachNIC(ctx, socket, NIC{
		Slot: 3, DeviceID: "nic-device-3", NetdevID: "nic-netdev-3", File: tap, MAC: "02:00:00:00:00:03",
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestQMPMonitorCleansPartialNICAndRetriesAfterDeviceAddFailure(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "qmp.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	}()

	type serverResult struct {
		commands []string
		netdev   bool
		device   bool
		err      error
	}
	done := make(chan serverResult, 1)
	go func() {
		result := serverResult{}
		defer func() { done <- result }()
		for attempt := 1; attempt <= 2; attempt++ {
			conn, acceptErr := listener.AcceptUnix()
			if acceptErr != nil {
				result.err = acceptErr
				return
			}
			attemptErr := func() error {
				defer func() {
					if closeErr := conn.Close(); closeErr != nil {
						result.err = errors.Join(result.err, closeErr)
					}
				}()
				writer := json.NewEncoder(conn)
				reader := json.NewDecoder(bufio.NewReader(conn))
				if err := writer.Encode(map[string]any{"QMP": map[string]any{}}); err != nil {
					return err
				}
				var request struct {
					Execute string `json:"execute"`
				}
				if err := reader.Decode(&request); err != nil {
					return err
				}
				result.commands = append(result.commands, request.Execute)
				if request.Execute != "qmp_capabilities" {
					return fmt.Errorf("command = %q, want qmp_capabilities", request.Execute)
				}
				if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
					return err
				}

				payload := make([]byte, 4096)
				control := make([]byte, syscall.CmsgSpace(4))
				count, controlCount, _, _, err := conn.ReadMsgUnix(payload, control)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(payload[:count], &request); err != nil {
					return err
				}
				result.commands = append(result.commands, request.Execute)
				messages, err := syscall.ParseSocketControlMessage(control[:controlCount])
				if err != nil || len(messages) != 1 {
					return fmt.Errorf("descriptor control messages = %d, %v", len(messages), err)
				}
				rights, err := syscall.ParseUnixRights(&messages[0])
				if err != nil || len(rights) != 1 {
					return fmt.Errorf("received descriptors = %v, %v", rights, err)
				}
				if err := syscall.Close(rights[0]); err != nil {
					return err
				}
				if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
					return err
				}

				reader = json.NewDecoder(bufio.NewReader(conn))
				if err := reader.Decode(&request); err != nil {
					return err
				}
				result.commands = append(result.commands, request.Execute)
				if request.Execute != "netdev_add" {
					return fmt.Errorf("command = %q, want netdev_add", request.Execute)
				}
				result.netdev = true
				if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
					return err
				}

				if err := reader.Decode(&request); err != nil {
					return err
				}
				result.commands = append(result.commands, request.Execute)
				if request.Execute != "device_add" {
					return fmt.Errorf("command = %q, want device_add", request.Execute)
				}
				if attempt == 1 {
					if err := writer.Encode(map[string]any{"error": map[string]any{"class": "GenericError", "desc": "injected device failure"}}); err != nil {
						return err
					}
					if err := reader.Decode(&request); err != nil {
						return err
					}
					result.commands = append(result.commands, request.Execute)
					if request.Execute != "netdev_del" {
						return fmt.Errorf("command = %q, want netdev_del", request.Execute)
					}
					result.netdev = false
					return writer.Encode(map[string]any{"return": map[string]any{}})
				}
				result.device = true
				return writer.Encode(map[string]any{"return": map[string]any{}})
			}()
			if attemptErr != nil {
				result.err = errors.Join(result.err, attemptErr)
				return
			}
		}
	}()

	tap, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tap.Close(); err != nil {
			t.Error(err)
		}
	}()
	nic := NIC{Slot: 3, DeviceID: "nic-device-3", NetdevID: "nic-netdev-3", File: tap}
	monitor := newMonitor()
	if err := monitor.AttachNIC(t.Context(), socket, nic); err == nil || !strings.Contains(err.Error(), "QMP device_add failed") {
		t.Fatalf("first AttachNIC() error = %v", err)
	}
	if err := monitor.AttachNIC(t.Context(), socket, nic); err != nil {
		t.Fatalf("retry AttachNIC() error = %v", err)
	}
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	want := []string{"qmp_capabilities", "getfd", "netdev_add", "device_add", "netdev_del", "qmp_capabilities", "getfd", "netdev_add", "device_add"}
	if !reflect.DeepEqual(result.commands, want) || !result.netdev || !result.device {
		t.Fatalf("commands = %#v, netdev = %t, device = %t; want %#v and a complete NIC", result.commands, result.netdev, result.device, want)
	}
}

func TestQMPMonitorSendsHumanCommandAndReturnsText(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	monitor := qmpMonitor{dial: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil }}
	done := make(chan error, 1)
	go func() {
		var runErr error
		defer func() { done <- errors.Join(runErr, serverConn.Close()) }()
		writer := json.NewEncoder(serverConn)
		reader := json.NewDecoder(bufio.NewReader(serverConn))
		if err := writer.Encode(map[string]any{"QMP": map[string]any{}}); err != nil {
			runErr = err
			return
		}
		var capabilities map[string]any
		if err := reader.Decode(&capabilities); err != nil {
			runErr = err
			return
		}
		if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
			runErr = err
			return
		}
		var request struct {
			Execute   string            `json:"execute"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := reader.Decode(&request); err != nil {
			runErr = err
			return
		}
		if request.Execute != "human-monitor-command" || request.Arguments["command-line"] != "info usernet" {
			runErr = fmt.Errorf("request = %#v", request)
			return
		}
		if err := writer.Encode(map[string]any{"return": "usernet output\r\n"}); err != nil {
			runErr = err
		}
	}()
	output, err := monitor.HumanMonitorCommand(t.Context(), "ignored", "info usernet")
	if err != nil || output != "usernet output\r\n" {
		t.Fatalf("output/error = %q, %v", output, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
