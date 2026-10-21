// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
)

// packetHeaders locates the outer IP and transport headers. Unadvertised tunnel
// and IPv6 extension offloads are rejected; ordinary non-offloaded frames pass.
func packetHeaders(frame []byte) (ip, transport int, protocol byte, valid bool) {
	if len(frame) < 14 {
		return
	}
	ip = 14
	ether := binary.BigEndian.Uint16(frame[12:14])
	for ether == 0x8100 || ether == 0x88a8 {
		if ip > 18 || len(frame) < ip+4 {
			return
		}
		ether = binary.BigEndian.Uint16(frame[ip+2 : ip+4])
		ip += 4
	}
	switch ether {
	case 0x0800:
		if len(frame) < ip+20 || frame[ip]>>4 != 4 || frame[ip]&15 < 5 || binary.BigEndian.Uint16(frame[ip+6:ip+8])&0x3fff != 0 {
			return
		}
		transport = ip + int(frame[ip]&15)*4
		protocol = frame[ip+9]
	case 0x86dd:
		if len(frame) < ip+40 || frame[ip]>>4 != 6 {
			return
		}
		transport = ip + 40
		protocol = frame[ip+6]
	default:
		return
	}
	valid = transport <= len(frame)
	return
}

func checksum(data []byte, sum uint32) uint16 {
	for len(data) >= 2 {
		sum += uint32(binary.BigEndian.Uint16(data))
		data = data[2:]
	}
	if len(data) != 0 {
		sum += uint32(data[0]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

// receiveChecksum is the folded, uncomplemented sum expected by mlx5e's
// CHECKSUM_COMPLETE path when cqe_checksum_full is not advertised. It covers
// the IP datagram, including extensions/fragments, but excludes VLAN headers
// and Ethernet padding. It does not assert that any protocol checksum is valid.
func receiveChecksum(frame []byte) uint16 {
	if len(frame) < 14 {
		return 0
	}
	ip := 14
	ether := binary.BigEndian.Uint16(frame[12:])
	for ether == 0x8100 || ether == 0x88a8 {
		if len(frame) < ip+4 {
			return 0
		}
		ether = binary.BigEndian.Uint16(frame[ip+2:])
		ip += 4
	}
	length := 0
	switch ether {
	case 0x0800:
		if len(frame) < ip+20 || frame[ip]>>4 != 4 {
			return 0
		}
		header := int(frame[ip]&15) * 4
		length = int(binary.BigEndian.Uint16(frame[ip+2:]))
		if header < 20 || length < header {
			return 0
		}
	case 0x86dd:
		if len(frame) < ip+40 || frame[ip]>>4 != 6 {
			return 0
		}
		length = 40 + int(binary.BigEndian.Uint16(frame[ip+4:]))
	default:
		return 0
	}
	if length > len(frame)-ip {
		return 0
	}
	return ^checksum(frame[ip:ip+length], 0)
}

func checksumPacket(frame []byte, flags byte) bool {
	if flags == 0 {
		return true
	}
	if flags&0x3f != 0 {
		return false
	}
	ip, l4, proto, ok := packetHeaders(frame)
	if !ok {
		return false
	}
	if flags&0x40 != 0 && frame[ip]>>4 == 4 {
		frame[ip+10], frame[ip+11] = 0, 0
		binary.BigEndian.PutUint16(frame[ip+10:], checksum(frame[ip:l4], 0))
	}
	if flags&0x80 == 0 {
		return true
	}
	pos := 0
	switch proto {
	case 6:
		if len(frame) < l4+20 {
			return false
		}
		pos = l4 + 16
	case 17:
		if len(frame) < l4+8 {
			return false
		}
		pos = l4 + 6
	default:
		return false
	}
	length := len(frame) - l4
	if length < 0 || length > 65535 {
		return false
	}
	sum := uint32(length) + uint32(proto)
	if frame[ip]>>4 == 4 {
		sum += uint32(^checksum(frame[ip+12:ip+20], 0))
	} else {
		sum += uint32(^checksum(frame[ip+8:ip+40], 0))
	}
	frame[pos], frame[pos+1] = 0, 0
	cs := checksum(frame[l4:], sum)
	if cs == 0 && proto == 17 {
		cs = 0xffff
	}
	binary.BigEndian.PutUint16(frame[pos:], cs)
	return true
}

// segmentTCP implements the bounded TCP segmentation advertised to mlx5e.
// Each segment receives its own IP length/ID, TCP sequence/flags and checksums.
func segmentTCP(frame []byte, mss int) ([][]byte, bool) {
	ip, tcp, proto, ok := packetHeaders(frame)
	if !ok || proto != 6 || len(frame) < tcp+20 || mss < 1 || len(frame) > 65536 {
		return nil, false
	}
	header := tcp + int(frame[tcp+12]>>4)*4
	if header < tcp+20 || header > len(frame) || mss > limits.MaxFrame-header {
		return nil, false
	}
	payload := frame[header:]
	count := max(1, (len(payload)+mss-1)/mss)
	if count > 64 {
		return nil, false
	}
	seq := binary.BigEndian.Uint32(frame[tcp+4:])
	packets := make([][]byte, 0, count)
	for start := 0; start < len(payload) || start == 0; start += mss {
		end := min(len(payload), start+mss)
		segment := make([]byte, header+end-start)
		copy(segment, frame[:header])
		copy(segment[header:], payload[start:end])
		binary.BigEndian.PutUint32(segment[tcp+4:], seq+uint32(start))
		if end < len(payload) {
			segment[tcp+13] &^= 0x09
		}
		if start != 0 {
			segment[tcp+13] &^= 0x80
		}
		if segment[ip]>>4 == 4 {
			binary.BigEndian.PutUint16(segment[ip+2:], uint16((len(segment)-ip)&0xffff))
			binary.BigEndian.PutUint16(segment[ip+4:], binary.BigEndian.Uint16(frame[ip+4:])+uint16((start/mss)&0xffff))
		} else {
			binary.BigEndian.PutUint16(segment[ip+4:], uint16((len(segment)-ip-40)&0xffff))
		}
		if !checksumPacket(segment, 0xc0) {
			return nil, false
		}
		packets = append(packets, segment)
	}
	return packets, true
}
