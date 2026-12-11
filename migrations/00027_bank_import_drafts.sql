-- +goose Up
ALTER TABLE transaction_draft_packages ADD COLUMN bank_import_state JSONB;

CREATE UNIQUE INDEX transaction_drafts_bank_import_submission
    ON transaction_draft_packages (author_id, (bank_import_state->>'InitialKey'))
    WHERE bank_import_state IS NOT NULL;

-- +goose Down
DROP INDEX transaction_drafts_bank_import_submission;
ALTER TABLE transaction_draft_packages DROP COLUMN bank_import_state;
