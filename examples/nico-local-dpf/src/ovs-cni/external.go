//go:build !ovs_cni_linked

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

// The explicit external delegate remains available for side-by-side diagnosis.
func main() { externalMain() }
