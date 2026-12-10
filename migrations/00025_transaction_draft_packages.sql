-- +goose Up
ALTER TABLE transactions ADD COLUMN revision BIGINT NOT NULL DEFAULT 1;

-- +goose StatementBegin
CREATE FUNCTION advance_transaction_revision() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    NEW.revision := OLD.revision + 1;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER advance_transaction_revision
BEFORE UPDATE ON transactions
FOR EACH ROW EXECUTE FUNCTION advance_transaction_revision();

CREATE TABLE transaction_draft_packages (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    author_id UUID NOT NULL REFERENCES users(id),
    source TEXT NOT NULL,
    version BIGINT NOT NULL DEFAULT 1,
    diagnostics JSONB,
    proposals JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    applied_at TIMESTAMPTZ
);

CREATE INDEX transaction_draft_packages_author_history
    ON transaction_draft_packages (author_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE transaction_draft_packages;
DROP TRIGGER advance_transaction_revision ON transactions;
DROP FUNCTION advance_transaction_revision();
ALTER TABLE transactions DROP COLUMN revision;
