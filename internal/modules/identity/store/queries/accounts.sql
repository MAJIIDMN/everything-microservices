-- name: CreateUser :execrows
-- Changes no row when the email has an account.
INSERT INTO identity.users (id, email, password_hash, display_name, role, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (email) DO NOTHING;

-- name: UserByEmail :one
SELECT * FROM identity.users WHERE email = $1;

-- name: UserByID :one
SELECT * FROM identity.users WHERE id = $1;

-- name: LockUser :one
-- Makes the steps of one user wait for each other until the transaction ends. NO KEY UPDATE lets
-- other transactions insert rows that refer to the user.
SELECT * FROM identity.users WHERE id = $1 FOR NO KEY UPDATE;

-- name: CreateRefreshToken :exec
INSERT INTO identity.refresh_tokens (id, user_id, family_id, token_hash, expires_at)
VALUES ($1, $2, $3, $4, $5);

-- name: RefreshTokenByHash :one
SELECT * FROM identity.refresh_tokens WHERE token_hash = $1;

-- name: UseRefreshToken :exec
UPDATE identity.refresh_tokens SET used_at = sqlc.arg(now)::timestamptz WHERE id = sqlc.arg(id);

-- name: RevokeFamily :exec
UPDATE identity.refresh_tokens SET used_at = sqlc.arg(now)::timestamptz
WHERE family_id = sqlc.arg(family_id) AND used_at IS NULL;

-- name: DeleteExpiredTokens :exec
DELETE FROM identity.refresh_tokens WHERE expires_at <= sqlc.arg(now);

-- name: LockRateLimit :exec
SELECT pg_advisory_xact_lock($1);

-- name: RateLimitHits :many
SELECT at FROM identity.rate_limit_hits WHERE key = $1 AND at > sqlc.arg(since) ORDER BY at;

-- name: AddRateLimitHit :exec
INSERT INTO identity.rate_limit_hits (id, key, at) VALUES ($1, $2, $3);

-- name: ClearRateLimit :exec
DELETE FROM identity.rate_limit_hits WHERE key = $1;

-- name: DeleteRateLimitHits :exec
DELETE FROM identity.rate_limit_hits WHERE at <= sqlc.arg(before);
