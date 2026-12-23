ALTER TABLE scorm_packages ADD COLUMN items TEXT NOT NULL DEFAULT '[]';

CREATE TABLE scorm_item_attempts (
    package_id TEXT NOT NULL REFERENCES scorm_packages(id) ON DELETE CASCADE,
    item_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'incomplete',
    score INTEGER NOT NULL DEFAULT 0,
    max_score INTEGER NOT NULL DEFAULT 0,
    lesson_location TEXT NOT NULL DEFAULT '',
    suspend_data TEXT NOT NULL DEFAULT '',
    session_time_seconds INTEGER NOT NULL DEFAULT 0,
    cmi_data TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (package_id, item_id, user_id)
);

CREATE INDEX idx_scorm_item_attempts_package_user ON scorm_item_attempts(package_id, user_id);
