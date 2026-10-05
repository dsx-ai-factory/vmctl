// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

type actionSTEJump struct {
	base, index, pd uint32
	pool            *hwsLeaf
}

func actionSTEError(condition string, values ...any) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 action STE validation failed", Fields: []diagnostic.Field{{Label: "condition", Value: condition}, {Label: "context", Value: fmt.Sprint(values...)}}}
}
func (m *Model) validateActionSTEJump(uid uint16, direction, position byte, param []byte) error {
	if len(param) != 16 {
		return actionSTEError("descriptor length", len(param), " expected 16")
	}
	if position != 3 {
		return actionSTEError("action position", position, " expected 3")
	}
	base := binary.BigEndian.Uint32(param[:4])
	def := binary.BigEndian.Uint32(param[4:8])
	if def != 0 || !allZero(param[8:]) {
		return actionSTEError("indexed jump requires trivial definer and zero hash size/reserved fields", fmt.Sprintf("%x", param))
	}
	pool := m.hwsLeaves[resourceKey{hwsSTE, base}]
	if pool == nil {
		return actionSTEError("STE allocation missing", base)
	}
	if pool.owner != uid {
		return actionSTEError("STE owner mismatch", base, " actual=", pool.owner, " expected=", uid)
	}
	if pool.count == 0 || base%pool.count != 0 {
		return actionSTEError("STE allocation base unaligned", base, " count=", pool.count)
	}
	if pool.context[17] != direction {
		return actionSTEError("STE direction mismatch", base, " actual=", pool.context[17], " expected=", direction)
	}
	return nil
}
func (m *Model) lookupActionSTE(j *actionSTEJump) (*flowEntry, error) {
	pool := m.hwsLeaves[resourceKey{hwsSTE, j.base}]
	if pool == nil || pool != j.pool {
		return nil, actionSTEError("jump target retired or replaced", j.base)
	}
	entry := pool.slots[j.index]
	if entry == nil {
		return nil, actionSTEError("action STE slot unprogrammed", j.base, " index=", j.index)
	}
	rtc := entry.rtc
	if rtc == nil || m.hwsLeaves[resourceKey{hwsRTC, entry.rtcID}] != rtc {
		return nil, actionSTEError("action RTC retired", entry.rtcID)
	}
	if rtc.context[16]&0xc0 != 0x40 || rtc.context[21] != 0 {
		return nil, actionSTEError("jump target is not an action table", entry.rtcID)
	}
	if rtc.owner != pool.owner || binary.BigEndian.Uint32(rtc.context[16:20])&0xffffff != j.pd {
		return nil, actionSTEError("action RTC owner or PD mismatch", entry.rtcID, " expected PD=", j.pd)
	}
	if m.hwsLeaves[resourceKey{hwsSTC, binary.BigEndian.Uint32(rtc.context[32:36])}] != entry.stc {
		return nil, actionSTEError("action STC allocation retired", entry.rtcID)
	}
	return &entry.flow, nil
}
