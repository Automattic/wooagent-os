-- Single-use sign-in codes for the web UI. A code is exchanged once for the
-- UI session token; only its SHA-256 hash is stored.
CREATE TABLE ui_signin_codes (
    code_hash  TEXT PRIMARY KEY,
    expires_at INTEGER NOT NULL, -- unix seconds
    created_at TEXT NOT NULL
);

-- Existing UI sessions are replaced once, and each browser signs in again.
DELETE FROM auth_tokens WHERE name = 'ui-session';
