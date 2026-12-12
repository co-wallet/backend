-- +goose Up
ALTER TABLE transaction_draft_packages ADD COLUMN rejected_at TIMESTAMPTZ;
ALTER TABLE transaction_draft_packages ADD CONSTRAINT transaction_draft_rejection_status
    CHECK (rejected_at IS NULL OR (applied_at IS NULL AND bank_import_state IS NOT NULL));

-- +goose Down
ALTER TABLE transaction_draft_packages DROP CONSTRAINT transaction_draft_rejection_status;
ALTER TABLE transaction_draft_packages DROP COLUMN rejected_at;
