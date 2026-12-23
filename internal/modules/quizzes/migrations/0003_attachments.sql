CREATE TABLE question_attachments (
    question_id TEXT PRIMARY KEY REFERENCES questions(id) ON DELETE CASCADE,
    id TEXT NOT NULL UNIQUE,
    file_name TEXT NOT NULL,
    mime_type TEXT NOT NULL,
    file_size INTEGER NOT NULL,
    created_at TEXT NOT NULL
);
