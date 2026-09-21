-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- +goose Up
ALTER TABLE machine_device_bindings ADD COLUMN lifecycle TEXT NOT NULL DEFAULT '[]';
ALTER TABLE virtual_devices ADD COLUMN controller_epoch TEXT NOT NULL DEFAULT '';
CREATE TABLE device_lifecycle_events (
    revision INTEGER PRIMARY KEY AUTOINCREMENT,
    machine_id TEXT NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
    generation TEXT NOT NULL,
    kind TEXT NOT NULL,
    power TEXT NOT NULL,
    event_key TEXT NOT NULL,
    UNIQUE(machine_id,event_key)
);
CREATE INDEX device_lifecycle_machine ON device_lifecycle_events(machine_id,revision);
CREATE TABLE device_power_requests (
    device_id TEXT NOT NULL REFERENCES virtual_devices(id) ON DELETE CASCADE,
    binding_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    status TEXT NOT NULL,
    failure TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(device_id,binding_id,request_id)
);

-- +goose Down
DROP TABLE device_power_requests;
DROP TABLE device_lifecycle_events;
ALTER TABLE virtual_devices DROP COLUMN controller_epoch;
ALTER TABLE machine_device_bindings DROP COLUMN lifecycle;
