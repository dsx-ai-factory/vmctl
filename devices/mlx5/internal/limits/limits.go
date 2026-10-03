// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package limits keeps firmware, PCI, and packet capacity consistent.
package limits

// MaxVFs is the device capacity. Saved NVConfig chooses the number exposed
// after host reset; the factory configuration continues to expose two VFs.
const MaxVFs = 32

// MaxMTU is the largest Linux Ethernet payload. mlx5's PMTU includes the
// Ethernet header, VLAN tag and FCS, which mlx5e subtracts from max_mtu.
const MaxMTU = 9216
const MaxFrame = MaxMTU + 22

// SoftwareQueueDepth bounds the internal switch, transport demultiplexer, and
// representor software queues. It has no hardware ring-size counterpart;
// packet queues drop overflow to isolate congested destinations, while reliable
// control queues retain backpressure. Raising it absorbs larger bursts.
const SoftwareQueueDepth = 1024
