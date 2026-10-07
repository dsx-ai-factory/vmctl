// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

// Reproduce the allocation failure observed after the vendor OVS abort. This
// models retained firmware allocations, not the vendor crash or the kernel's
// uverbs cleanup sequence: their exact failing teardown order is not yet known.
func TestFlowCounterRestartWithRetainedAllocation(t *testing.T) {
	for _, tc := range []struct {
		name string
		log  byte
	}{
		{"one_counter", 0},
		{"vendor_pool", 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := sfManager(t)
			oldUID := steeringUID(t, m)
			oldPD := mustCommand(t, m, 0x800, steeringRequest(oldUID, 16))
			oldPool := mustCommand(t, m, 0x939, counterPDRequest(oldUID, oldPD, tc.log))

			// Closing a context before releasing its objects cannot reclaim
			// those objects: the model reports RESOURCE_BUSY (6).
			closeOld := make([]byte, 16)
			binary.BigEndian.PutUint16(closeOld[10:], oldUID)
			ownerStatus(t, m, 0xa06, closeOld, 16, 6)

			newUID := steeringUID(t, m)
			newPD := mustCommand(t, m, 0x800, steeringRequest(newUID, 16))
			request := counterPDRequest(newUID, newPD, 15)
			// DOCA requests 2^15 counters, the entire device budget. Even
			// one retained counter prevents this request from succeeding.
			ownerStatus(t, m, 0x939, request, 16, 0xf)
			ownerStatus(t, m, 0x939, request, 16, 0xf)

			// A replacement process may not release another context's pool.
			release := steeringRequest(newUID, 16)
			binary.BigEndian.PutUint32(release[8:], oldPool)
			ownerStatus(t, m, 0x93a, release, 16, 3)
			ownerStatus(t, m, 0x939, request, 16, 0xf)

			// Complete the original owner's teardown, without resetting the
			// device or enlarging its budget. The identical request now fits.
			binary.BigEndian.PutUint16(release[2:], oldUID)
			mustCommand(t, m, 0x93a, release)
			binary.BigEndian.PutUint32(release[8:], oldPD)
			mustCommand(t, m, 0x801, release)
			mustCommand(t, m, 0xa06, closeOld)
			pool := mustCommand(t, m, 0x939, request)
			query := steeringRequest(newUID, 32)
			binary.BigEndian.PutUint32(query[28:], pool+32767)
			ownerStatus(t, m, 0x93b, query, 32, 0)
		})
	}
}
