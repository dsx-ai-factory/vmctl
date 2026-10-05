// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/bits"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
)

// The NODNIC Ethernet interface is used by the upstream iPXE golan driver.
// Its control registers are accessed through PCI VSC space 4; packet DMA uses
// the same memory and PacketLink as the ordinary mlx5 command interface.
// Reference: iPXE 6262f108, mlx_nodnic and nodnic_shomron_prm.h wire layouts.
const (
	prebootBase  = 0x2000
	prebootPort  = prebootBase + 0x100
	prebootUAR   = 3
	prebootCQLog = 10
	prebootKey   = 0x100
)

type prebootRing struct {
	high, low          uint32
	producer, consumer uint16
}

func (r *prebootRing) geometry(stride uint32) (uint64, uint32) {
	log := r.low & 0x3f
	if log < 4 || log > 12 {
		return 0, 0
	}
	address := uint64(r.high)<<32 | uint64(r.low&^0xfff)
	if address == 0 || address > ^uint64(0)-(1<<log) {
		return 0, 0
	}
	return address, (1 << log) / stride
}

type prebootState struct {
	active, fault             bool
	control                   uint32
	tx, rx                    prebootRing
	cqHigh, cqLow, cqProducer uint32
	registers                 [0x180 / 4]uint32
}

// Latch once so repeated polling cannot flood the log. Do not include packet
// payloads: queue geometry and descriptor fields identify the rejection.
func (m *Model) faultPreboot(reason, format string, args ...any) {
	p := &m.preboot
	if p.fault {
		return
	}
	p.fault = true
	if m.ResourceTrace != nil {
		m.ResourceTrace("mlx5 preboot-fault reason=%s active=%t control=%#x tx_base=%#x tx_log=%d tx_producer=%d tx_consumer=%d rx_base=%#x rx_log=%d rx_producer=%d rx_consumer=%d cq_base=%#x cq_producer=%d detail=%s",
			reason, p.active, p.control, uint64(p.tx.high)<<32|uint64(p.tx.low&^0xfff), p.tx.low&0x3f, p.tx.producer, p.tx.consumer,
			uint64(p.rx.high)<<32|uint64(p.rx.low&^0xfff), p.rx.low&0x3f, p.rx.producer, p.rx.consumer,
			uint64(p.cqHigh)<<32|uint64(p.cqLow), p.cqProducer, fmt.Sprintf(format, args...))
	}
}

func (m *Model) ReadPreboot(address uint32) uint32 {
	p := &m.preboot
	switch address {
	case 0x1fc:
		if !m.firmwareAvailable() {
			return 1<<26 | 1<<31
		}
		return 1 << 26
	case 0x240:
		return prebootBase
	case 0x14:
		if p.active {
			return 1 << 9
		}
		return 0
	case prebootBase:
		return 1<<24 | 1<<16 | 1<<14 | 1<<13
	case prebootBase + 4:
		return 12<<24 | 1 // 4 KiB maximum ring, PD 1
	case prebootBase + 8:
		return prebootKey
	case prebootBase + 0x10:
		return uint32(m.port.mac[0])<<24 | uint32(m.port.mac[1])<<16
	case prebootBase + 0x14:
		return binary.BigEndian.Uint32(m.port.mac[2:])
	case prebootBase + 0x1c:
		return 1 << 29 // UAR transmit doorbell
	case prebootBase + 0x20:
		return 12
	case prebootPort:
		v := uint32(1 << 4) // Ethernet
		if p.fault {
			v |= 1 << 31
		}
		if p.active && p.control&(1<<31) != 0 && m.linkUp() {
			v |= 3
		}
		return v
	case prebootPort + 4:
		return p.control
	case prebootPort + 8:
		return uint32(binary.BigEndian.Uint16(m.port.mac[:2]))
	case prebootPort + 12:
		return binary.BigEndian.Uint32(m.port.mac[2:])
	case prebootPort + 0x68:
		return p.cqHigh
	case prebootPort + 0x6c:
		return p.cqLow | prebootCQLog
	case prebootPort + 0x8c:
		return 1 // send QPN
	case prebootPort + 0xcc:
		return 2 // receive QPN
	case prebootPort + 0x108:
		return prebootUAR
	case prebootPort + 0x118:
		return 1
	}
	if address >= prebootPort && address < prebootPort+0x180 && address%4 == 0 {
		return p.registers[(address-prebootPort)/4]
	}
	return 0
}

func (m *Model) WritePreboot(address, value uint32) {
	if !m.firmwareAvailable() {
		return
	}
	p := &m.preboot
	if address == 0x14 {
		if value&(1<<8) != 0 && p.active {
			*p = prebootState{}
			m.enabled, m.initialized = false, false
			m.hostFunctionsChanged()
		} else if value&(1<<9) != 0 && !m.enabled && !m.initialized {
			*p = prebootState{active: true}
			m.enabled, m.initialized = true, true
			m.hostFunctionsChanged()
		}
		return
	}
	if !p.active || address%4 != 0 || address < prebootPort || address >= prebootPort+0x180 {
		return
	}
	p.registers[(address-prebootPort)/4] = value
	switch address - prebootPort {
	case 4:
		// Closing the port retires all DMA ownership before the driver frees
		// its buffers. A later open starts new queue counters.
		if p.control&(1<<31) != 0 && value&(1<<31) == 0 {
			p.tx, p.rx = prebootRing{}, prebootRing{}
			p.cqHigh, p.cqLow, p.cqProducer = 0, 0, 0
		}
		p.control = value
	case 0x68:
		p.cqHigh = value
		p.cqProducer = 0
	case 0x6c:
		p.cqLow = value &^ 0xfff
		p.cqProducer = 0
	case 0x80:
		p.tx.high = value
	case 0x84:
		p.tx.low = value
		p.tx.consumer, p.tx.producer = 0, 0
	case 0x88:
		p.tx.producer = uint16((value >> 8) & 0xffff)
	case 0xc0:
		p.rx.high = value
	case 0xc4:
		p.rx.low = value
		p.rx.consumer, p.rx.producer = 0, 0
	case 0xc8:
		p.rx.producer = uint16((value >> 8) & 0xffff)
	}
	if m.notifier != nil {
		m.notifier.Notify()
	}
}

func (m *Model) prebootDoorbell(offset, value uint64, size uint32) {
	if offset>>12 != prebootUAR {
		return
	}
	low := offset & 0xfff
	if (size == 8 || size == 4) && (low == 0x800 || low == 0x900) {
		word := bits.ReverseBytes32(uint32(value & 0xffffffff))
		if word&0xff == 0x0a {
			m.preboot.tx.producer = uint16((word>>8)&0xffff) + 1
			if m.notifier != nil {
				m.notifier.Notify()
			}
		}
	}
}

// Firmware polls this CQ and does not acknowledge every completion. Its CQ
// has 1024 entries, exceeding the combined maximum TX (64) and RX (256) ring
// capacities. Reusing a work slot requires consuming its previous completion.
func (m *Model) completePreboot(send bool, counter uint16, length uint32) error {
	p := &m.preboot
	address := uint64(p.cqHigh)<<32 | uint64(p.cqLow)
	if address == 0 || address > ^uint64(0)-(64<<prebootCQLog) {
		m.faultPreboot("invalid-cq", "completion queue address is zero or overflows")
		return nil
	}
	address += uint64(p.cqProducer&((1<<prebootCQLog)-1)) * 64
	var entry [64]byte
	if send {
		binary.BigEndian.PutUint32(entry[56:], 1)
	} else {
		binary.BigEndian.PutUint32(entry[32:], 2)
		entry[63] = 2 << 4
	}
	binary.BigEndian.PutUint32(entry[44:], length)
	binary.BigEndian.PutUint16(entry[60:], counter)
	entry[63] |= byte((p.cqProducer >> prebootCQLog) & 1)
	// Release ownership last, after all data and completion fields are visible.
	if err := m.memory.Write(address, entry[:63]); err != nil {
		return dmaFailure("write preboot completion", err)
	}
	if err := m.memory.Write(address+63, entry[63:]); err != nil {
		return dmaFailure("release preboot completion", err)
	}
	p.cqProducer++
	return nil
}

func (m *Model) handlePreboot() (result error) {
	p := &m.preboot
	if !p.active || p.fault || p.control>>30 != 3 || !m.linkUp() {
		return nil
	}
	cq := uint64(p.cqHigh)<<32 | uint64(p.cqLow)
	if cq == 0 || cq > ^uint64(0)-(64<<prebootCQLog) {
		m.faultPreboot("invalid-cq", "completion queue address is zero or overflows")
		return nil
	}
	defer func() {
		if result != nil {
			p.fault = true
		}
	}()
	for budget := 0; budget < 64; budget++ {
		progress := false
		if p.tx.consumer != p.tx.producer {
			base, count := p.tx.geometry(64)
			if count == 0 || uint32(uint16(p.tx.producer-p.tx.consumer)) > count {
				m.faultPreboot("invalid-tx-ring", "capacity=%d pending=%d", count, uint16(p.tx.producer-p.tx.consumer))
				return nil
			}
			var wqe [64]byte
			if err := m.memory.Read(base+uint64(uint32(p.tx.consumer)&(count-1))*64, wqe[:]); err != nil {
				return dmaFailure("read preboot send WQE", err)
			}
			n := binary.BigEndian.Uint32(wqe[48:])
			address := binary.BigEndian.Uint64(wqe[56:])
			if wqe[3] != 0x0a || binary.BigEndian.Uint16(wqe[1:]) != p.tx.consumer || binary.BigEndian.Uint32(wqe[4:]) != 1<<8|4 || binary.BigEndian.Uint16(wqe[28:]) != 14 || binary.BigEndian.Uint32(wqe[52:]) != prebootKey || n > limits.MaxFrame-14 || address > ^uint64(0)-uint64(n) {
				m.faultPreboot("invalid-tx-wqe", "opcode=%#x counter=%d qpn_ds=%#x inline_header=%d key=%#x length=%d address=%#x", wqe[3], binary.BigEndian.Uint16(wqe[1:]), binary.BigEndian.Uint32(wqe[4:]), binary.BigEndian.Uint16(wqe[28:]), binary.BigEndian.Uint32(wqe[52:]), n, address)
				return nil
			}
			frame := make([]byte, int(n)+14)
			copy(frame, wqe[30:44])
			if n != 0 {
				if err := m.memory.Read(address, frame[14:]); err != nil {
					return dmaFailure("read preboot send payload", err)
				}
			}
			if m.link.TryTransmit(frame) {
				if err := m.completePreboot(true, p.tx.consumer, n+14); err != nil {
					return err
				}
				p.tx.consumer++
				progress = true
			}
		}
		if p.rx.consumer != p.rx.producer {
			base, count := p.rx.geometry(16)
			if count == 0 || uint32(uint16(p.rx.producer-p.rx.consumer)) > count {
				m.faultPreboot("invalid-rx-ring", "capacity=%d pending=%d", count, uint16(p.rx.producer-p.rx.consumer))
				return nil
			}
			frame, ok := m.link.TryReceive()
			if ok {
				progress = true
				frameLength := len(frame)
				if frameLength < 14 || frameLength > limits.MaxFrame {
					continue
				}
				broadcast := bytes.Equal(frame[:6], []byte{255, 255, 255, 255, 255, 255})
				if p.control&(1<<29) == 0 && !broadcast && !bytes.Equal(frame[:6], m.port.mac[:]) && !(p.control&(1<<28) != 0 && frame[0]&1 != 0) {
					continue
				}
				var wqe [16]byte
				if err := m.memory.Read(base+uint64(uint32(p.rx.consumer)&(count-1))*16, wqe[:]); err != nil {
					return dmaFailure("read preboot receive WQE", err)
				}
				length := binary.BigEndian.Uint32(wqe[:])
				address := binary.BigEndian.Uint64(wqe[8:])
				if binary.BigEndian.Uint32(wqe[4:]) != prebootKey || uint64(len(frame)) > uint64(length) || address > ^uint64(0)-uint64(len(frame)) {
					m.faultPreboot("invalid-rx-wqe", "key=%#x capacity=%d frame_length=%d address=%#x", binary.BigEndian.Uint32(wqe[4:]), length, frameLength, address)
					return nil
				}
				if err := m.memory.Write(address, frame); err != nil {
					return dmaFailure("write preboot receive payload", err)
				}
				if err := m.completePreboot(false, p.rx.consumer, uint32(frameLength)); err != nil {
					return err
				}
				p.rx.consumer++
			}
		}
		if !progress {
			return nil
		}
	}
	if m.notifier != nil {
		m.notifier.Notify()
	}
	return nil
}
