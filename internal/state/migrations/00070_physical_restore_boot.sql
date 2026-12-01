-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: MIT
-- +goose Up
ALTER TABLE machine_physical_devices ADD COLUMN restore_boot_id TEXT NOT NULL DEFAULT '';
-- +goose Down
ALTER TABLE machine_physical_devices DROP COLUMN restore_boot_id;
