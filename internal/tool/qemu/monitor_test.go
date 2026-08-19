package qemu

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
)

func TestQMPMonitorNegotiatesAndSendsCommand(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	monitor := qmpMonitor{dial: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil }}
	done := make(chan error, 1)
	go func() {
		defer func() { _ = serverConn.Close() }()
		writer := json.NewEncoder(serverConn)
		reader := json.NewDecoder(bufio.NewReader(serverConn))
		if err := writer.Encode(map[string]any{"QMP": map[string]any{"version": map[string]any{}}}); err != nil {
			done <- err
			return
		}
		for _, want := range []string{"qmp_capabilities", "stop"} {
			var request map[string]string
			if err := reader.Decode(&request); err != nil {
				done <- err
				return
			}
			if request["execute"] != want {
				done <- fmt.Errorf("command = %q, want %q", request["execute"], want)
				return
			}
			if err := writer.Encode(map[string]any{"return": map[string]any{}}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	if err := monitor.Execute(t.Context(), "ignored", "stop"); err != nil {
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
		defer func() { _ = serverConn.Close() }()
		writer := json.NewEncoder(serverConn)
		reader := json.NewDecoder(bufio.NewReader(serverConn))
		_ = writer.Encode(map[string]any{"QMP": map[string]any{}})
		var capabilities map[string]any
		if err := reader.Decode(&capabilities); err != nil {
			done <- err
			return
		}
		_ = writer.Encode(map[string]any{"return": map[string]any{}})
		var request struct {
			Execute   string            `json:"execute"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := reader.Decode(&request); err != nil {
			done <- err
			return
		}
		if request.Execute != "human-monitor-command" || request.Arguments["command-line"] != "info usernet" {
			done <- fmt.Errorf("request = %#v", request)
			return
		}
		_ = writer.Encode(map[string]any{"return": "usernet output\r\n"})
		done <- nil
	}()
	output, err := monitor.HumanMonitorCommand(t.Context(), "ignored", "info usernet")
	if err != nil || output != "usernet output\r\n" {
		t.Fatalf("output/error = %q, %v", output, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
