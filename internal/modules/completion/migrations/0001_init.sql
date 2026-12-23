CREATE TABLE course_completion_settings (
    course_id TEXT PRIMARY KEY REFERENCES courses(id) ON DELETE CASCADE,
    enabled INTEGER NOT NULL DEFAULT 0,
    require_assignments INTEGER NOT NULL DEFAULT 1,
    require_quizzes INTEGER NOT NULL DEFAULT 1,
    min_grade_percent INTEGER NOT NULL DEFAULT 0,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL
);

CREATE TABLE course_completions (
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    completed_at TEXT NOT NULL,
    PRIMARY KEY (course_id, user_id)
);
