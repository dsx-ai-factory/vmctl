// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package profiling

import (
	"encoding/json"
	"errors"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/commandcapture"
	"net/http"
	"testing"
	"time"
)

func TestCommandCaptureHTTP(t *testing.T) {
	lease := acquire(t)
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(lease.URL() + "/debug/mlx5/commands?seconds=0")
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusBadRequest {
		t.Fatal(response.Status)
	}
	done := make(chan error, 1)
	go func() {
		response, err := client.Get(lease.URL() + "/debug/mlx5/commands?seconds=1")
		if err != nil {
			done <- err
			return
		}
		var snapshot commandcapture.Snapshot
		err = json.NewDecoder(response.Body).Decode(&snapshot)
		err = errors.Join(err, response.Body.Close())
		if response.StatusCode != http.StatusOK || len(snapshot.Records) == 0 {
			err = errors.Join(err, errors.New("missing command capture"))
		}
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if finish := commandcapture.Begin("test", 1, []byte{1}, 1); finish != nil {
			finish([]byte{0}, nil)
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
