-- +goose Up
ALTER TABLE transaction_draft_packages
    ADD COLUMN expense_cost_filter JSONB,
    ADD COLUMN expense_cost_key TEXT;

CREATE UNIQUE INDEX transaction_draft_packages_active_expense_cost
    ON transaction_draft_packages (author_id, expense_cost_key)
    WHERE expense_cost_key IS NOT NULL AND applied_at IS NULL;

-- +goose Down
DROP INDEX transaction_draft_packages_active_expense_cost;
ALTER TABLE transaction_draft_packages
    DROP COLUMN expense_cost_filter,
    DROP COLUMN expense_cost_key;
