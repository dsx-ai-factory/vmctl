// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package model implements the BlueField-3 host RShim register and FIFO boundary.
// Register offsets are BAR-relative, after the upstream PCI backend's channel
// translation. See rshim_regs.h and rshim_pcie.c at upstream revision
// 3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d. This is not a BlueField boot ROM.
package model

const (
	VendorID  = 0x15b3
	DeviceID  = 0xc2d4
	BARSize   = 8 << 20
	BootWords = 512
	TMWords   = 256

	FabricDimension      uint64 = 0x0110
	SoftwareInterrupt    uint64 = 0x0318 // Released bfb-install's SWINT2 notification.
	ResetControl         uint64 = 0x0500
	BootControl          uint64 = 0x0528
	WatchdogControl      uint64 = 0x0f0000 // WDOG1 channel 0xf, control offset 0.
	ScratchBufferControl uint64 = 0x0600
	ScratchBufferData    uint64 = 0x0610
	Uptime               uint64 = 0x0630
	Scratchpad1          uint64 = 0x0c40
	Scratchpad2          uint64 = 0x0c48
	Scratchpad3          uint64 = 0x0c50
	Scratchpad6          uint64 = 0x0c68
	Semaphore0           uint64 = 0x0f10
	BootFIFOCount        uint64 = 0x1000
	BootFIFOData         uint64 = 0x2000
	HostToTileData       uint64 = 0x4000
	TileToHostData       uint64 = 0x5000
	HostToTileStatus     uint64 = 0x6000
	TileToHostStatus     uint64 = 0x6100
	// BF3 YU_CHANNEL maps to BAR offset 0x400000. The OPN is 16 bytes,
	// read in dwords starting at an address that is not qword aligned.
	OPN uint64 = 0x409bdc

	ResetKey     uint64 = 0xca710001
	ResetPending uint64 = 1 << 33
)
