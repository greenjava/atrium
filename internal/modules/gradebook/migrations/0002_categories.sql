CREATE TABLE gradebook_categories (
    id TEXT PRIMARY KEY,
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    weight INTEGER NOT NULL,
    position INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_gradebook_categories_course ON gradebook_categories(course_id, position);

CREATE TABLE gradebook_category_items (
    category_id TEXT NOT NULL REFERENCES gradebook_categories(id) ON DELETE CASCADE,
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    item_key TEXT NOT NULL,
    PRIMARY KEY (category_id, item_key)
);

CREATE UNIQUE INDEX idx_gradebook_category_items_item ON gradebook_category_items(course_id, item_key);
