package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/domain"
)

type GuestAgentProvider struct{ PollInterval time.Duration }

type agentResponse struct {
	Return json.RawMessage `json:"return"`
	Error  *struct {
		Class string `json:"class"`
		Desc  string `json:"desc"`
	} `json:"error"`
}

func (p GuestAgentProvider) Check(ctx context.Context, machine domain.Machine, spec domain.ProbeSpec) domain.ProbeObservation {
	if machine.Runtime == nil || machine.Runtime.GuestAgentPath == "" {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "QEMU guest agent transport is not exposed"}
	}
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", machine.Runtime.GuestAgentPath)
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: connectionReason(ctx, err)}
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	client := agentClient{conn: conn, reader: bufio.NewReader(conn)}
	if err := client.sync(); err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "guest-agent synchronization failed"}
	}
	var info struct {
		Supported []struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"supported_commands"`
	}
	if err := client.call("guest-info", nil, &info); err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "guest-agent capabilities are unavailable"}
	}
	for _, required := range []string{"guest-exec", "guest-exec-status"} {
		found := false
		for _, command := range info.Supported {
			if command.Name == required && command.Enabled {
				found = true
			}
		}
		if !found {
			return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "guest agent RPC " + required + " is disabled"}
		}
	}
	arguments := map[string]any{"path": spec.Command[0], "capture-output": true}
	if len(spec.Command) > 1 {
		arguments["arg"] = spec.Command[1:]
	}
	var started struct {
		PID int `json:"pid"`
	}
	if err := client.call("guest-exec", arguments, &started); err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "guest command was rejected"}
	}
	interval := p.PollInterval
	if interval == 0 {
		interval = 100 * time.Millisecond
	}
	for {
		var status struct {
			Exited   bool   `json:"exited"`
			ExitCode int    `json:"exitcode"`
			OutData  string `json:"out-data"`
			ErrData  string `json:"err-data"`
		}
		if err := client.call("guest-exec-status", map[string]any{"pid": started.PID}, &status); err != nil {
			if ctx.Err() != nil {
				return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: "host timeout; guest process may still be running"}
			}
			return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "guest command status is unavailable"}
		}
		if status.Exited {
			if status.ExitCode == 0 {
				return domain.ProbeObservation{Status: domain.ProbeHealthy, ExitCode: &status.ExitCode, Detail: "command completed"}
			}
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, ExitCode: &status.ExitCode, Detail: fmt.Sprintf("command exited with status %d", status.ExitCode)}
		}
		if !waitInterval(ctx, interval) {
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: "host timeout; guest process may still be running"}
		}
	}
}

type agentClient struct {
	conn   net.Conn
	reader *bufio.Reader
}

func (c agentClient) sync() error {
	if _, err := c.conn.Write([]byte{0xff}); err != nil {
		return fmt.Errorf("guest agent synchronize: %w", err)
	}
	request, err := json.Marshal(map[string]any{"execute": "guest-sync-delimited", "arguments": map[string]any{"id": 1}})
	if err != nil {
		return err
	}
	if _, err := c.conn.Write(append(request, '\n')); err != nil {
		return fmt.Errorf("guest agent synchronize: %w", err)
	}
	for {
		line, err := c.reader.ReadBytes('\n')
		if err != nil {
			return fmt.Errorf("guest agent synchronize: %w", err)
		}
		if delimiter := bytes.LastIndexByte(line, 0xff); delimiter >= 0 {
			line = line[delimiter+1:]
		}
		var response agentResponse
		if json.Unmarshal(line, &response) != nil {
			continue
		}
		if response.Error != nil {
			return fmt.Errorf("guest agent synchronize: %s: %s", response.Error.Class, response.Error.Desc)
		}
		var result int
		if json.Unmarshal(response.Return, &result) == nil && result == 1 {
			return nil
		}
	}
}

func (c agentClient) call(command string, arguments any, result any) error {
	request := map[string]any{"execute": command}
	if arguments != nil {
		request["arguments"] = arguments
	}
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if _, err := c.conn.Write(data); err != nil {
		return fmt.Errorf("guest agent %s: %w", command, err)
	}
	line, err := c.reader.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("guest agent %s: %w", command, err)
	}
	line = []byte(strings.TrimLeft(string(line), "\xff"))
	var response agentResponse
	if err := json.Unmarshal(line, &response); err != nil {
		return fmt.Errorf("guest agent %s response: %w", command, err)
	}
	if response.Error != nil {
		return fmt.Errorf("guest agent %s: %s: %s", command, response.Error.Class, response.Error.Desc)
	}
	if result != nil && len(response.Return) != 0 {
		if err := json.Unmarshal(response.Return, result); err != nil {
			return fmt.Errorf("guest agent %s result: %w", command, err)
		}
	}
	return nil
}

func decodeAgentOutput(stdout, stderr string) string {
	var values []string
	for _, raw := range []string{stdout, stderr} {
		if raw == "" {
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			values = append(values, "invalid base64 guest output")
			continue
		}
		values = append(values, string(decoded))
	}
	return bounded(strings.Join(values, "\n"))
}
