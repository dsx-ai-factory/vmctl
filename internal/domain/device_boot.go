// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package domain

// DeviceBootSelection identifies immutable, daemon-owned boot media. Devices
// send bytes and never select host paths or machine identities.
type DeviceBootSelection struct {
	ID        string `json:"id"`
	DeviceID  string `json:"device_id"`
	Port      string `json:"port"`
	BindingID string `json:"binding_id"`
	Epoch     string `json:"epoch"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

type DeviceBootMedia struct {
	DeviceBootSelection
	TargetID string `json:"target_id"`
	Phase    string `json:"phase"`
}
