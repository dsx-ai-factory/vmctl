// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux || !cgo

package guest

import "github.com/nvidia-dev/vmctl/internal/diagnostic"

type BAR struct{}

func unsupportedBAR() error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "Device control BAR access requires Linux and a cgo build"}
}

func OpenSnapshotBAR(string) (*BAR, error) { return nil, unsupportedBAR() }
func OpenPacketBAR(string) (*BAR, error)   { return nil, unsupportedBAR() }

func OpenBAR(string) (*BAR, error)       { return nil, unsupportedBAR() }
func (*BAR) Read(uint64) (uint64, error) { return 0, unsupportedBAR() }
func (*BAR) Write(uint64, uint64) error  { return unsupportedBAR() }
func (*BAR) Close() error                { return nil }
