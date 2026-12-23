CREATE TABLE lti_tools (
    id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    client_id TEXT NOT NULL,
    deployment_id TEXT NOT NULL,
    initiate_login_url TEXT NOT NULL,
    launch_url TEXT NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (org_id, client_id)
);

CREATE INDEX idx_lti_tools_org ON lti_tools(org_id);

CREATE TABLE lti_platform_keys (
    id TEXT PRIMARY KEY,
    kid TEXT NOT NULL,
    private_key_pem TEXT NOT NULL,
    created_at TEXT NOT NULL
);
