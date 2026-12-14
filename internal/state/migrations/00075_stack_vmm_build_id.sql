-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: MIT

-- +goose Up
ALTER TABLE stack_registrations ADD COLUMN vmm_build_id TEXT;

-- +goose Down
ALTER TABLE stack_registrations DROP COLUMN vmm_build_id;
