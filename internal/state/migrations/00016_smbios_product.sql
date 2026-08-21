-- +goose Up
ALTER TABLE machines ADD COLUMN smbios_product TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE machines DROP COLUMN smbios_product;
