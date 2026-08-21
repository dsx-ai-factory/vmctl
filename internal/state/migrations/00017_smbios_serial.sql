-- +goose Up
ALTER TABLE machines ADD COLUMN smbios_serial TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE machines DROP COLUMN smbios_serial;
