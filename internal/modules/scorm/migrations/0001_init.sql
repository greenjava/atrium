CREATE TABLE scorm_packages (
    id TEXT PRIMARY KEY,
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    version TEXT NOT NULL DEFAULT 'SCORM 1.2',
    launch_path TEXT NOT NULL,
    file_size INTEGER NOT NULL DEFAULT 0,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX idx_scorm_packages_course ON scorm_packages(course_id);

CREATE TABLE scorm_attempts (
    package_id TEXT NOT NULL REFERENCES scorm_packages(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'incomplete',
    score INTEGER NOT NULL DEFAULT 0,
    max_score INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (package_id, user_id)
);
