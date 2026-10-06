// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"testing"
)

func (m *Model) scanHWSRQTActive(id uint32) bool {
	for key, rtc := range m.hwsLeaves {
		if key.kind != hwsRTC {
			continue
		}
		uses := func(e *hwsEntry) bool {
			if e.flow.kind != 2 {
				return false
			}
			tir := m.objects[resourceKey{0x900, e.flow.destination}]
			return tir != nil && get(tir.context, "tirc", "disp_type") == 1 && get32(tir.context, "tirc", "indirect_table") == id
		}
		for _, e := range rtc.entries {
			if uses(e) {
				return true
			}
		}
		for _, e := range rtc.indexed {
			if uses(e) {
				return true
			}
		}
	}
	return false
}

func TestHWSRQTUsageCommitAndRetire(t *testing.T) {
	for _, retire := range []string{"delete", "retire", "reset"} {
		t.Run(retire, func(t *testing.T) {
			m, mem, _, uid, uar, sq, rtc, stc, _, _, _ := ownedNICGraph(t)
			_, rq := makeHairpinPair(t, m, uid, 16, 10)
			rid, _ := rssTable(t, m, uid, rq)
			tid := mustCommand(t, m, 0x900, rssInput(uid, rid))
			mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tid))
			check := func(want bool) {
				t.Helper()
				if got := m.hwsRQTActive(rid); got != want || got != m.scanHWSRQTActive(rid) {
					t.Fatalf("usage=%v scan=%v want=%v", got, m.scanHWSRQTActive(rid), want)
				}
			}
			frame := ethernetFrame()
			check(false)
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
			check(true)
			// Replacement of the same rule must not leak a second reference.
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, false, frame))
			check(true)
			if retire == "reset" {
				m.resetResources()
			} else if retire == "retire" {
				m.retireHWS(hwsRTC, rtc, m.hwsLeaves[resourceKey{hwsRTC, rtc}])
			} else {
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
			}
			check(false)
		})
	}
}
