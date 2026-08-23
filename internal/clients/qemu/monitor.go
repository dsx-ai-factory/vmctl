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
	"strconv"
	"syscall"
)

type qmpMonitor struct {
	dial func(context.Context, string, string) (net.Conn, error)
}

type queryStatusResult struct {
	Status string `json:"status"`
}

func newMonitor() qmpMonitor {
	dialer := &net.Dialer{}
	return qmpMonitor{dial: dialer.DialContext}
}

func (m qmpMonitor) Execute(ctx context.Context, socket, command string) error {
	_, err := m.execute(ctx, socket, command, nil)
	return err
}

func (m qmpMonitor) HumanMonitorCommand(ctx context.Context, socket, command string) (string, error) {
	result, err := m.execute(ctx, socket, "human-monitor-command", map[string]any{"command-line": command})
	if err != nil {
		return "", err
	}
	var output string
	if err := json.Unmarshal(result, &output); err != nil {
		return "", fmt.Errorf("decode QMP human-monitor-command response: %w", err)
	}
	return output, nil
}

func (m qmpMonitor) Status(ctx context.Context, socket string) (RuntimeState, error) {
	result, err := m.execute(ctx, socket, "query-status", nil)
	if err != nil {
		return "", err
	}
	var status queryStatusResult
	if err := json.Unmarshal(result, &status); err != nil {
		return "", fmt.Errorf("decode QMP query-status response: %w", err)
	}
	if status.Status == "paused" {
		return RuntimePaused, nil
	}
	return RuntimeRunning, nil
}

func (m qmpMonitor) AttachNIC(ctx context.Context, socket string, nic NIC) (returnErr error) {
	if nic.File == nil {
		return errors.New("attach QMP NIC: TAP descriptor is missing")
	}
	conn, err := m.dial(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("connect QMP: %w", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close QMP connection: %w", closeErr))
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return fmt.Errorf("set QMP deadline: %w", err)
		}
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("attach QMP NIC: connection does not support descriptor passing")
	}
	decoder := json.NewDecoder(bufio.NewReader(conn))
	encoder := json.NewEncoder(conn)
	var greeting map[string]json.RawMessage
	if err := decoder.Decode(&greeting); err != nil {
		return fmt.Errorf("read QMP greeting: %w", err)
	}
	if _, ok := greeting["QMP"]; !ok {
		return errors.New("invalid QMP greeting")
	}
	if _, err := qmpExecute(decoder, encoder, "qmp_capabilities", nil); err != nil {
		return err
	}
	fdName := "nic-tap-" + strconv.Itoa(nic.Slot)
	request, err := json.Marshal(map[string]any{
		"execute": "getfd", "arguments": map[string]any{"fdname": fdName},
	})
	if err != nil {
		return fmt.Errorf("encode QMP getfd: %w", err)
	}
	request = append(request, '\n')
	written, rightsWritten, err := unixConn.WriteMsgUnix(request, syscall.UnixRights(int(nic.File.Fd())), nil)
	if err != nil {
		return fmt.Errorf("send QMP getfd: %w", err)
	}
	if written != len(request) || rightsWritten == 0 {
		return fmt.Errorf("send QMP getfd: short write (%d/%d bytes, %d control bytes)", written, len(request), rightsWritten)
	}
	if _, err := qmpReadResponse(decoder, "getfd"); err != nil {
		return err
	}
	if _, err := qmpExecute(decoder, encoder, "netdev_add", map[string]any{
		"type": "tap", "id": nic.NetdevID, "fd": fdName,
	}); err != nil {
		_, cleanupErr := qmpExecute(decoder, encoder, "closefd", map[string]any{"fdname": fdName})
		return errors.Join(err, cleanupErr)
	}
	model := nic.Model
	if model == "" {
		model = "virtio-net-pci"
	}
	arguments := map[string]any{
		"driver": model, "id": nic.DeviceID, "netdev": nic.NetdevID,
		"bus": "nic-slot-" + strconv.Itoa(nic.Slot), "addr": "0x0",
	}
	if nic.MAC != "" {
		arguments["mac"] = nic.MAC
	}
	if _, err := qmpExecute(decoder, encoder, "device_add", arguments); err != nil {
		_, cleanupErr := qmpExecute(decoder, encoder, "netdev_del", map[string]any{"id": nic.NetdevID})
		return errors.Join(err, cleanupErr)
	}
	return returnErr
}

func (m qmpMonitor) execute(ctx context.Context, socket, command string, arguments map[string]any) (_ json.RawMessage, returnErr error) {
	conn, err := m.dial(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("connect QMP: %w", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close QMP connection: %w", closeErr))
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return nil, fmt.Errorf("set QMP deadline: %w", err)
		}
	}
	decoder := json.NewDecoder(bufio.NewReader(conn))
	encoder := json.NewEncoder(conn)
	var greeting map[string]json.RawMessage
	if err := decoder.Decode(&greeting); err != nil {
		return nil, fmt.Errorf("read QMP greeting: %w", err)
	}
	if _, ok := greeting["QMP"]; !ok {
		return nil, errors.New("invalid QMP greeting")
	}
	if _, err := qmpExecute(decoder, encoder, "qmp_capabilities", nil); err != nil {
		return nil, err
	}
	return qmpExecute(decoder, encoder, command, arguments)
}

func qmpExecute(decoder *json.Decoder, encoder *json.Encoder, command string, arguments map[string]any) (json.RawMessage, error) {
	request := map[string]any{"execute": command}
	if arguments != nil {
		request["arguments"] = arguments
	}
	if err := encoder.Encode(request); err != nil {
		return nil, fmt.Errorf("send QMP %s: %w", command, err)
	}
	return qmpReadResponse(decoder, command)
}

func qmpReadResponse(decoder *json.Decoder, command string) (json.RawMessage, error) {
	for {
		var response map[string]json.RawMessage
		if err := decoder.Decode(&response); err != nil {
			return nil, fmt.Errorf("read QMP %s response: %w", command, err)
		}
		if _, event := response["event"]; event {
			continue
		}
		if raw, failed := response["error"]; failed {
			return nil, fmt.Errorf("QMP %s failed: %s", command, raw)
		}
		if raw, returned := response["return"]; returned {
			return raw, nil
		}
	}
}
