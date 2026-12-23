CREATE TABLE group_restrictions (
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    content_type TEXT NOT NULL,
    content_id TEXT NOT NULL,
    group_id TEXT NOT NULL REFERENCES course_groups(id) ON DELETE CASCADE,
    PRIMARY KEY (content_type, content_id, group_id)
);

CREATE INDEX idx_group_restrictions_content ON group_restrictions(course_id, content_type, content_id);
