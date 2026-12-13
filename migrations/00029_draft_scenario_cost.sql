-- +goose Up
ALTER TABLE transaction_draft_packages ADD COLUMN scenario_cost JSONB;

-- +goose Down
ALTER TABLE transaction_draft_packages DROP COLUMN scenario_cost;
