-- +goose Up
CREATE TABLE mcp_connections (
    id          UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        VARCHAR(100) NOT NULL,
    scope       TEXT        NOT NULL CHECK (scope = 'read'),
    token_hash  BYTEA       UNIQUE NOT NULL CHECK (octet_length(token_hash) = 32),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at  TIMESTAMPTZ
);

CREATE INDEX mcp_connections_user_id_idx ON mcp_connections (user_id, created_at DESC, id);

-- +goose Down
DROP TABLE mcp_connections;
