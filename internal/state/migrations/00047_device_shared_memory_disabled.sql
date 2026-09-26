-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- +goose Up
ALTER TABLE virtual_devices ADD COLUMN shared_memory_disabled INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE virtual_devices DROP COLUMN shared_memory_disabled;
