-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: MIT
-- +goose Up
ALTER TABLE machine_boot_intents ADD COLUMN restore_execution TEXT NOT NULL DEFAULT '';
ALTER TABLE machine_boot_intents ADD COLUMN leave_paused INTEGER NOT NULL DEFAULT 0;
-- +goose Down
ALTER TABLE machine_boot_intents DROP COLUMN leave_paused;
ALTER TABLE machine_boot_intents DROP COLUMN restore_execution;
