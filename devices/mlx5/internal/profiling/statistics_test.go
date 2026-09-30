// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package profiling

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

func TestStatisticsHTTPAttachmentLifetime(t *testing.T) {
	t.Setenv("VM_MLX5_PPROF", "1")
	first, second := acquire(t), acquire(t)
	a, b := &statistics.Collection{}, &statistics.Collection{}
	first.Observe("dpu", a)
	second.Observe("dpu", b)
	a.Group("pf").Add(statistics.RXNoBuffer, 7)
	b.Group("pf").Add(statistics.RXNoBuffer, 9)
	client := &http.Client{Timeout: 5 * time.Second}
	type entry struct {
		ID         uint64
		Attachment string
		Groups     map[string]map[string]uint64
	}
	read := func() []entry {
		t.Helper()
		response, err := client.Get(second.URL() + "/debug/mlx5/stats")
		if err != nil {
			t.Fatal(err)
		}
		var entries []entry
		decodeErr := json.NewDecoder(response.Body).Decode(&entries)
		if err := errors.Join(decodeErr, response.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || response.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("response: %v", response)
		}
		return entries
	}
	entries := read()
	if len(entries) != 2 || entries[0].ID == entries[1].ID || entries[0].Groups["pf"]["rx_no_buffer_drops"] != 7 || entries[1].Groups["pf"]["rx_no_buffer_drops"] != 9 {
		t.Fatalf("same-named attachment counters merged: %v", entries)
	}
	secondID := entries[1].ID
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	entries = read()
	if len(entries) != 1 || entries[0].ID != secondID || entries[0].Attachment != "dpu" {
		t.Fatalf("closed attachment retained: %v", entries)
	}
}
