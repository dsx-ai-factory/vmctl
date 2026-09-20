// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package limits keeps firmware, PCI, and packet capacity consistent.
package limits

// MaxVFs is the device capacity. Saved NVConfig chooses the number exposed
// after host reset; the factory configuration continues to expose two VFs.
const MaxVFs = 16
