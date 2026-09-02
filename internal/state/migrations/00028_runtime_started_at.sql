-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- +goose Up
ALTER TABLE machine_runtimes ADD COLUMN started_at TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE machine_runtimes DROP COLUMN started_at;
