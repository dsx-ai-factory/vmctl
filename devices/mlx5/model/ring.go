// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// dmaRing stores only guest addresses. Every transfer returns through this
// function's PCI DMA context, including page and ring-boundary crossings.
type dmaRing struct {
	pages                         []uint64
	baseOffset                    uint64
	pageShift, logSize, logStride uint
}

func parseRing(pas []byte, logPage, logSize, logStride uint) (dmaRing, bool) {
	r := dmaRing{pageShift: 12 + logPage, logSize: logSize, logStride: logStride}
	if logPage > 18 || logSize > 15 || logStride > 8 || logSize+logStride > 24 {
		return r, false
	}
	size := uint64(1) << (logSize + logStride)
	pageSize := uint64(1) << r.pageShift
	count := (size + pageSize - 1) / pageSize
	if uint64(len(pas)) != count*8 {
		return r, false
	}
	r.pages = make([]uint64, count)
	for i := range r.pages {
		address := binary.BigEndian.Uint64(pas[i*8:])
		if address == 0 || address&(pageSize-1) != 0 || address > ^uint64(0)-pageSize+1 {
			return dmaRing{}, false
		}
		r.pages[i] = address
	}
	return r, true
}

func (m *Model) ringTransfer(r dmaRing, offset uint64, data []byte, write bool) error {
	size := uint64(1) << (r.logSize + r.logStride)
	if len(r.pages) == 0 || uint64(len(data)) > size {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 queue transfer exceeds its ring"}
	}
	for len(data) > 0 {
		offset &= size - 1
		physicalOffset := offset + r.baseOffset
		index := physicalOffset >> r.pageShift
		address := r.pages[index] + (physicalOffset & ((1 << r.pageShift) - 1))
		n := min(uint64(len(data)), (1<<r.pageShift)-(physicalOffset&((1<<r.pageShift)-1)), size-offset)
		var err error
		if write {
			err = m.memory.Write(address, data[:n])
		} else {
			err = m.memory.Read(address, data[:n])
		}
		if err != nil {
			return dmaFailure("transfer queue memory", err)
		}
		data = data[n:]
		offset += n
	}
	return nil
}
