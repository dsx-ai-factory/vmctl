-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- +goose Up
ALTER TABLE machine_runtimes ADD COLUMN accelerator TEXT NOT NULL DEFAULT 'auto' CHECK (accelerator IN ('auto', 'kvm', 'tcg'));

-- +goose Down
ALTER TABLE machine_runtimes DROP COLUMN accelerator;
