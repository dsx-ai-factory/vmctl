-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- +goose Up
ALTER TABLE image_versions ADD COLUMN build_input_json TEXT;

-- +goose Down
ALTER TABLE image_versions DROP COLUMN build_input_json;
