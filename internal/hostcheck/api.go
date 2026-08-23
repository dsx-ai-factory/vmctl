// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package hostcheck owns discovery of the external executables required by VM.
package hostcheck

type Client interface {
	Inspect() ([]Check, error)
}

type Check struct {
	Name       string
	Executable string
	Required   bool
	Available  bool
	Path       string
}
