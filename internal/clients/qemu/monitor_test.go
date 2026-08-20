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
