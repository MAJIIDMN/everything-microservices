-- Accounts, refresh tokens and rate limits.

CREATE TABLE users (
    id            uuid PRIMARY KEY,
    email         text NOT NULL CONSTRAINT uq_users_email UNIQUE,
    password_hash text NOT NULL,
    display_name  text NOT NULL,
    role          text NOT NULL,
    created_at    timestamptz NOT NULL,
    CONSTRAINT ck_users_email_lower CHECK (email = lower(email)),
    CONSTRAINT ck_users_role CHECK (role IN ('learner', 'instructor'))
);

-- One link in a chain of rotated tokens. used_at is also set when a token is revoked.
CREATE TABLE refresh_tokens (
    id         uuid PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES users (id),
    family_id  uuid NOT NULL,
    token_hash bytea NOT NULL CONSTRAINT uq_refresh_tokens_token_hash UNIQUE,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz
);
CREATE INDEX ix_refresh_tokens_user_id ON refresh_tokens (user_id);
CREATE INDEX ix_refresh_tokens_family_id ON refresh_tokens (family_id);
-- The worker deletes what is too old. It finds those rows with these indexes.
CREATE INDEX ix_refresh_tokens_expires_at ON refresh_tokens (expires_at);

-- key is a hash, so the table holds neither emails nor addresses.
CREATE TABLE rate_limit_hits (
    id  uuid PRIMARY KEY,
    key bytea NOT NULL,
    at  timestamptz NOT NULL
);
CREATE INDEX ix_rate_limit_hits_key_at ON rate_limit_hits (key, at);
CREATE INDEX ix_rate_limit_hits_at ON rate_limit_hits (at);
