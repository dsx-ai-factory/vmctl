-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: MIT
-- +goose Up
-- The saved runtime is the write-ahead record of every power transition: it
-- is added before QEMU is launched, marked cleaning before QEMU is stopped,
-- and removed once the machine is off. Count those steps where they are
-- committed, so no path that changes a machine's power can skip the count.
ALTER TABLE machines ADD COLUMN power_generation INTEGER NOT NULL DEFAULT 0;
-- +goose StatementBegin
CREATE TRIGGER machine_power_runtime_added AFTER INSERT ON machine_runtimes
BEGIN
  UPDATE machines SET power_generation=power_generation+1 WHERE id=NEW.machine_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER machine_power_runtime_changed AFTER UPDATE OF generation,phase ON machine_runtimes
WHEN OLD.generation IS NOT NEW.generation OR OLD.phase IS NOT NEW.phase
BEGIN
  UPDATE machines SET power_generation=power_generation+1 WHERE id=NEW.machine_id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER machine_power_runtime_removed AFTER DELETE ON machine_runtimes
BEGIN
  UPDATE machines SET power_generation=power_generation+1 WHERE id=OLD.machine_id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER machine_power_runtime_removed;
DROP TRIGGER machine_power_runtime_changed;
DROP TRIGGER machine_power_runtime_added;
ALTER TABLE machines DROP COLUMN power_generation;
