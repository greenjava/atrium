CREATE TABLE grade_items (
    id TEXT PRIMARY KEY,
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    max_score INTEGER NOT NULL,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_grade_items_course ON grade_items(course_id);

CREATE TABLE grade_item_grades (
    item_id TEXT NOT NULL REFERENCES grade_items(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    grade INTEGER NOT NULL,
    feedback TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (item_id, user_id)
);
