CREATE TABLE questions (
    id TEXT PRIMARY KEY,
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    prompt TEXT NOT NULL,
    points INTEGER NOT NULL DEFAULT 1,
    multiple_answers INTEGER NOT NULL DEFAULT 0,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_questions_course ON questions(course_id);

CREATE TABLE question_options (
    id TEXT PRIMARY KEY,
    question_id TEXT NOT NULL REFERENCES questions(id) ON DELETE CASCADE,
    text TEXT NOT NULL,
    is_correct INTEGER NOT NULL DEFAULT 0,
    position INTEGER NOT NULL
);

CREATE INDEX idx_question_options_question ON question_options(question_id, position);

CREATE TABLE quizzes (
    id TEXT PRIMARY KEY,
    course_id TEXT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    due_at TEXT NOT NULL DEFAULT '',
    max_attempts INTEGER NOT NULL DEFAULT 1,
    created_by TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_quizzes_course ON quizzes(course_id);

CREATE TABLE quiz_questions (
    quiz_id TEXT NOT NULL REFERENCES quizzes(id) ON DELETE CASCADE,
    question_id TEXT NOT NULL REFERENCES questions(id) ON DELETE RESTRICT,
    position INTEGER NOT NULL,
    PRIMARY KEY (quiz_id, question_id)
);

CREATE INDEX idx_quiz_questions_quiz ON quiz_questions(quiz_id, position);

CREATE TABLE quiz_attempts (
    id TEXT PRIMARY KEY,
    quiz_id TEXT NOT NULL REFERENCES quizzes(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    submitted_at TEXT NOT NULL,
    score INTEGER NOT NULL,
    max_score INTEGER NOT NULL
);

CREATE INDEX idx_quiz_attempts_quiz_user ON quiz_attempts(quiz_id, user_id);

CREATE TABLE quiz_attempt_answers (
    attempt_id TEXT NOT NULL REFERENCES quiz_attempts(id) ON DELETE CASCADE,
    question_id TEXT NOT NULL,
    selected_options TEXT NOT NULL,
    correct_options TEXT NOT NULL,
    points INTEGER NOT NULL,
    awarded_points INTEGER NOT NULL,
    PRIMARY KEY (attempt_id, question_id)
);
