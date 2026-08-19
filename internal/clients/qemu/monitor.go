package qemu

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
)

type qmpMonitor struct {
	dial func(context.Context, string, string) (net.Conn, error)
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
