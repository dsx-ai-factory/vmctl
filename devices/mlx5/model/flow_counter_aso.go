// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

// The ASO opmod is advertised by GENERAL.flow_access_aso_opc_mod, rather
// than fixed by the PRM. Counter immediate IDs address groups of four.
const flowCounterASOOpmod byte = 5

func (m *Model) prepareCounterASO(sq *nicObject, wqe []byte) (func(), bool, error) {
	if len(wqe) != 128 || wqe[0] != flowCounterASOOpmod {
		return nil, false, nil
	}
	ctrl := wqe[16:64]
	// DPDK ASO BYTEWISE_64BYTE/OR with both conditions ALWAYS_FALSE.
	// Vendor uses mask zero; public DPDK uses all ones. Neither writes.
	if binary.BigEndian.Uint64(ctrl[:8])&1 == 0 || binary.BigEndian.Uint32(ctrl[12:16]) != 0x40000040 || !allZero(ctrl[16:40]) || (binary.BigEndian.Uint64(ctrl[40:48]) != 0 && binary.BigEndian.Uint64(ctrl[40:48]) != ^uint64(0)) || !allZero(wqe[64:]) {
		return nil, false, nil
	}
	address := binary.BigEndian.Uint64(ctrl[:8]) &^ uint64(1)
	key := binary.BigEndian.Uint32(ctrl[8:12])
	pd := get32(sq.context[48:], "wq", "pd")
	uid := sq.owner
	index := binary.BigEndian.Uint32(wqe[12:16])
	if index >= flowCounterIDLimit/4 || !m.counterASOKeyRange(uid, key, pd, address) {
		return nil, false, nil
	}
	base := index * 4
	var data [64]byte
	present := false
	for n := uint32(0); n < 4; n++ {
		c := m.flowCounters[base+n]
		if c == nil {
			continue
		}
		if c.owner != uid || c.pd == 0 || c.pd != pd {
			return nil, false, nil
		}
		present = true
		binary.BigEndian.PutUint64(data[n*16:], c.packets)
		binary.BigEndian.PutUint64(data[n*16+8:], c.octets)
	}
	if !present {
		return nil, false, nil
	}
	var ok bool
	var err error
	if m.registeredKeys[key>>8] == nil {
		ok, err = m.keyTransfer(key, pd, address, data[:], true)
	} else {
		ok, err = m.receiveKeyWrite(uid, key, pd, address, data[:])
	}
	if err != nil || !ok {
		return nil, false, err
	}
	return nil, true, nil
}

// ibv_reg_mr uses the trusted kernel CREATE_MKEY/UMR path, rather than
// a DEVX UMEM-backed key. Such a key may authorize this user ASO only as
// bounded MTT registration into the same user-owned PD. PA keys never qualify.
func (m *Model) counterASOKeyRange(uid uint16, key, pd uint32, address uint64) bool {
	if m.registeredKeys[key>>8] != nil {
		return m.receiveKeyRange(uid, key, pd, address, 64)
	}
	return m.userKernelMTTWriteRange(uid, key, pd, address, 64)
}
