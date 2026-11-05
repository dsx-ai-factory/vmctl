-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: MIT
-- +goose Up
CREATE TABLE machine_netboot_mode (
 machine_id TEXT PRIMARY KEY REFERENCES machines(id) ON DELETE CASCADE,
 mode TEXT NOT NULL
);
-- +goose Down
DROP TABLE machine_netboot_mode;
