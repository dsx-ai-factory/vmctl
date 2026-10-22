// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package endpoint

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const guestLogPrefix = "\x1b]777;vmctl-rshim;"
const guestLogLimit = len(guestLogPrefix) + 2 + 1200 // Severity and up to 900 message bytes.

// guestLogDecoder carries explicit guest-originated records over the virtual
// UART. It does not interpret ordinary console output as OS readiness. Like
// hardware bfrshlog, this reports what the guest writes, without authenticating
// the guest's claims. The original bytes still reach the serial console.
type guestLogDecoder struct {
	frame []byte
}

func (d *guestLogDecoder) feed(data []byte, emit func(installerRecord), warn func(error)) {
	for _, b := range data {
		if b == '\x1b' {
			d.frame = append(d.frame[:0], b)
			continue
		}
		if len(d.frame) == 0 {
			continue
		}
		if len(d.frame) < len(guestLogPrefix) {
			if b != guestLogPrefix[len(d.frame)] {
				d.frame = d.frame[:0]
			} else {
				d.frame = append(d.frame, b)
			}
			continue
		}
		if b == '\x07' {
			record, err := decodeGuestLog(string(d.frame[len(guestLogPrefix):]))
			if err != nil {
				warn(err)
			} else {
				emit(record)
			}
			d.frame = d.frame[:0]
			continue
		}
		if len(d.frame) == guestLogLimit || b < 32 || b > 126 {
			warn(invalidGuestLog("frame exceeded its size limit or contained a control byte", nil))
			d.frame = d.frame[:0]
			continue
		}
		d.frame = append(d.frame, b)
	}
}

func decodeGuestLog(payload string) (installerRecord, error) {
	level, encoded, found := strings.Cut(payload, ";")
	if !found || len(level) != 1 || level[0] < '0' || level[0] > '3' {
		return installerRecord{}, invalidGuestLog("severity must be 0 through 3", nil)
	}
	message, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return installerRecord{}, invalidGuestLog("message is not canonical base64", err)
	}
	if len(message) == 0 || len(message) > 900 {
		return installerRecord{}, invalidGuestLog("message must contain 1 through 900 bytes", nil)
	}
	for _, b := range message {
		if b < 32 || b > 126 {
			return installerRecord{}, invalidGuestLog("message must contain printable ASCII bytes", nil)
		}
	}
	return installerRecord{uint8(level[0] - '0'), string(message)}, nil
}

func invalidGuestLog(detail string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: fmt.Sprintf("RShim guest log rejected: %s", detail), Cause: cause,
	}
}
