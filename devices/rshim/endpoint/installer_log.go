// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/devices/rshim/model"
)

type installerRecord struct {
	level   uint8
	message string
}

// The virtual platform has no physical bfrshlog sysfs interface. During BFB
// boot only, relay the stock installer's actual timestamped status lines from
// UART into the host scratch log. Ordinary console bytes remain unchanged.
// A partial/oversize/binary line never manufactures a completion observation.
type installerDecoder struct {
	line    []byte
	discard bool
	done    bool
}

func (d *installerDecoder) feed(data []byte, emit func(installerRecord)) {
	for _, b := range data {
		if d.done {
			return
		}
		if b == '\n' {
			if !d.discard {
				d.parse(emit)
			}
			d.line = d.line[:0]
			d.discard = false
		} else if b != '\r' && !d.discard {
			if b < 32 || b > 126 || len(d.line) >= 1000 {
				d.discard = true
				d.line = d.line[:0]
			} else {
				d.line = append(d.line, b)
			}
		}
	}
}

func (d *installerDecoder) parse(emit func(installerRecord)) {
	line := string(d.line)
	if len(line) < 12 || line[0] != '[' || line[3] != ':' || line[6] != ':' || line[9:11] != "] " {
		return
	}
	for _, i := range []int{1, 2, 4, 5, 7, 8} {
		if line[i] < '0' || line[i] > '9' {
			return
		}
	}
	if line[1:3] > "23" || line[4:6] > "59" || line[7:9] > "59" {
		return
	}
	for _, prefix := range []struct {
		text  string
		level uint8
	}{{"INFO: ", 0}, {"WARNING: ", 1}, {"WARN: ", 1}, {"ERROR: ", 2}, {"ERR ", 2}} {
		if message, ok := strings.CutPrefix(line[11:], prefix.text); ok && message != "" {
			emit(installerRecord{prefix.level, message})
			// Later console sessions are not installation status producers.
			d.done = prefix.level == 0 && message == "Rebooting..."
			return
		}
	}
}

func (t Transport) relayInstallerLogs(ctx context.Context, session uint64, records <-chan installerRecord) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		var record installerRecord
		select {
		case <-ctx.Done():
			return ctx.Err()
		case record = <-records:
		}
		for {
			err := t.Board.AppendLogLevel(session, record.level, record.message)
			if err == nil {
				break
			}
			if !errors.Is(err, model.ErrFull) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
		}
	}
}
