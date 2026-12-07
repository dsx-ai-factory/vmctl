-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: MIT
-- +goose Up
CREATE TABLE machine_physical_devices (
 machine_id TEXT NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
 ordinal INTEGER NOT NULL,
 name TEXT NOT NULL,
 source TEXT NOT NULL,
 host_pci_address TEXT NOT NULL UNIQUE,
 pci_address TEXT NOT NULL,
 restore_unbound INTEGER NOT NULL DEFAULT 0,
 driver_override TEXT NOT NULL DEFAULT '',
 PRIMARY KEY (machine_id, ordinal),
 UNIQUE (machine_id, name)
);
-- +goose Down
DROP TABLE machine_physical_devices;
