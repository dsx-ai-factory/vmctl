-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: MIT

-- +goose Up
ALTER TABLE machines ADD COLUMN network_first INTEGER NOT NULL DEFAULT 0 CHECK(network_first IN (0,1));

-- +goose Down
ALTER TABLE machines DROP COLUMN network_first;
