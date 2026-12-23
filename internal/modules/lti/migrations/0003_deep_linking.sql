CREATE TABLE lti_deep_link_requests (
    token TEXT PRIMARY KEY,
    tool_id TEXT NOT NULL REFERENCES lti_tools(id) ON DELETE CASCADE,
    course_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE lti_deep_links (
    id TEXT PRIMARY KEY,
    tool_id TEXT NOT NULL REFERENCES lti_tools(id) ON DELETE CASCADE,
    course_id TEXT NOT NULL,
    title TEXT NOT NULL,
    url TEXT NOT NULL,
    custom TEXT NOT NULL DEFAULT '{}',
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX idx_lti_deep_links_course ON lti_deep_links(course_id, created_at);
