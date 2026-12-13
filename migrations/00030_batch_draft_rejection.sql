-- +goose Up
ALTER TABLE transaction_draft_packages DROP CONSTRAINT transaction_draft_rejection_status;
ALTER TABLE transaction_draft_packages ADD CONSTRAINT transaction_draft_rejection_status
    CHECK (rejected_at IS NULL OR (applied_at IS NULL AND (bank_import_state IS NOT NULL OR source = 'transaction_batch')));

-- +goose Down
ALTER TABLE transaction_draft_packages DROP CONSTRAINT transaction_draft_rejection_status;
ALTER TABLE transaction_draft_packages ADD CONSTRAINT transaction_draft_rejection_status
    CHECK (rejected_at IS NULL OR (applied_at IS NULL AND bank_import_state IS NOT NULL));
