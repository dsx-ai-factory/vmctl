-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- +goose Up
-- Restrict deletion until the lifecycle owner has removed backing storage.
CREATE TABLE device_boot_media (
    id TEXT PRIMARY KEY,
    device_id TEXT NOT NULL REFERENCES virtual_devices(id) ON DELETE RESTRICT,
    port TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    epoch TEXT NOT NULL,
    target_id TEXT NOT NULL UNIQUE REFERENCES machines(id) ON DELETE RESTRICT,
    sha256 TEXT NOT NULL CHECK(length(sha256)=64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
    size_bytes INTEGER NOT NULL CHECK(size_bytes>0 AND size_bytes<=4294967296),
    phase TEXT NOT NULL CHECK(phase IN ('creating','ready'))
);

-- +goose Down
DROP TABLE device_boot_media;
