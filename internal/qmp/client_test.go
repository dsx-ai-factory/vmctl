package qmp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
)

func TestExecuteNegotiatesAndSendsCommand(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	client := Client{Dial: func(context.Context, string, string) (net.Conn, error) {
		return clientConn, nil
	}}
	done := make(chan error, 1)
	go func() {
		defer serverConn.Close()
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
	if err := client.Execute(context.Background(), "ignored", "stop"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
