// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !race

package contentdigest

// raceEnabled is true when the race detector is on; it makes sync.Pool drop
// items on purpose, so tests cannot assert buffer reuse.
const raceEnabled = false
