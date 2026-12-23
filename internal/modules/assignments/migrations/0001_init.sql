CREATE TABLE assignments (
    id TEXT PRIMARY KEY,
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    due_at TEXT NOT NULL DEFAULT '',
    max_score INTEGER NOT NULL DEFAULT 100,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_assignments_course ON assignments(course_id);

CREATE TABLE assignment_submissions (
    assignment_id TEXT NOT NULL REFERENCES assignments(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    content TEXT NOT NULL,
    submitted_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    grade INTEGER,
    feedback TEXT NOT NULL DEFAULT '',
    graded_at TEXT NOT NULL DEFAULT '',
    graded_by TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (assignment_id, user_id)
);

CREATE INDEX idx_assignment_submissions_user ON assignment_submissions(user_id);
