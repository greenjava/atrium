ALTER TABLE lti_tools ADD COLUMN jwks_url TEXT NOT NULL DEFAULT '';

CREATE TABLE lti_access_tokens (
    token_hash TEXT PRIMARY KEY,
    tool_id TEXT NOT NULL REFERENCES lti_tools(id) ON DELETE CASCADE,
    org_id TEXT NOT NULL,
    scopes TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX idx_lti_access_tokens_tool ON lti_access_tokens(tool_id);
