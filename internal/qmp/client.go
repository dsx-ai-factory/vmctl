package qmp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
)

type Client struct {
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

func NewClient() Client {
	dialer := &net.Dialer{}
	return Client{Dial: dialer.DialContext}
}

func (c Client) Execute(ctx context.Context, socket, command string) error {
	conn, err := c.Dial(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("connect QMP: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return fmt.Errorf("set QMP deadline: %w", err)
		}
	}

	decoder := json.NewDecoder(bufio.NewReader(conn))
	encoder := json.NewEncoder(conn)
	var response map[string]json.RawMessage
	if err := decoder.Decode(&response); err != nil {
		return fmt.Errorf("read QMP greeting: %w", err)
	}
	if _, ok := response["QMP"]; !ok {
		return fmt.Errorf("invalid QMP greeting")
	}
	if err := execute(decoder, encoder, "qmp_capabilities"); err != nil {
		return err
	}
	return execute(decoder, encoder, command)
}

func execute(decoder *json.Decoder, encoder *json.Encoder, command string) error {
	if err := encoder.Encode(map[string]string{"execute": command}); err != nil {
		return fmt.Errorf("send QMP %s: %w", command, err)
	}
	for {
		var response map[string]json.RawMessage
		if err := decoder.Decode(&response); err != nil {
			return fmt.Errorf("read QMP %s response: %w", command, err)
		}
		if _, event := response["event"]; event {
			continue
		}
		if raw, failed := response["error"]; failed {
			return fmt.Errorf("QMP %s failed: %s", command, raw)
		}
		if _, returned := response["return"]; returned {
			return nil
		}
	}
}
