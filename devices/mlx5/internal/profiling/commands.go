// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package profiling

import (
	"encoding/json"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/commandcapture"
	"log"
	"net/http"
	"strconv"
	"time"
)

func (s *server) serveCommands(w http.ResponseWriter, r *http.Request) {
	seconds, err := strconv.Atoi(r.URL.Query().Get("seconds"))
	if err != nil || seconds < 1 || seconds > 60 {
		http.Error(w, "firmware capture requires seconds between 1 and 60", http.StatusBadRequest)
		return
	}
	capture, err := commandcapture.Start()
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer capture.Stop()
	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()
	select {
	case <-r.Context().Done():
		return
	case <-timer.C:
	}
	snapshot := capture.Stop()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(snapshot); err != nil {
		log.Printf("warning: %v", failure("cannot write mlx5 firmware capture", err))
	}
}
