// Package quizzes manages question banks, multiple-choice quizzes and attempts.
package quizzes

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/groupaccess"
	"github.com/jwaechter/atrium/internal/platform/module"
	"github.com/jwaechter/atrium/internal/platform/notify"
)

// Sentinel errors.
var (
	ErrForbidden          = errors.New("quizzes: forbidden")
	ErrQuestionNotFound   = errors.New("quizzes: question not found")
	ErrQuizNotFound       = errors.New("quizzes: quiz not found")
	ErrAttemptNotFound    = errors.New("quizzes: attempt not found")
	ErrQuestionInUse      = errors.New("quizzes: question is used by a quiz")
	ErrAttemptsExhausted  = errors.New("quizzes: attempts exhausted")
	ErrQuizClosed         = errors.New("quizzes: quiz is closed")
	ErrQuizEmpty          = errors.New("quizzes: quiz has no questions")
	ErrAttachmentNotFound = errors.New("quizzes: question attachment not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "quizzes: validation failed" }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "quizzes",
		Version:      "0.1.0",
		Description:  "Question banks, multiple-choice quizzes, attempts and auto-grading",
		Dependencies: []string{"courses", "identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("quizzes: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_advanced.sql")
	if err != nil {
		panic(fmt.Sprintf("quizzes: read migration 0002: %v", err))
	}
	third, err := migrationsFS.ReadFile("migrations/0003_attachments.sql")
	if err != nil {
		panic(fmt.Sprintf("quizzes: read migration 0003: %v", err))
	}
	return []database.Migration{
		{Module: "quizzes", Version: 1, Name: "init", SQL: string(first)},
		{Module: "quizzes", Version: 2, Name: "advanced", SQL: string(second)},
		{Module: "quizzes", Version: 3, Name: "attachments", SQL: string(third)},
	}
}

// Question types.
const (
	QuestionTypeMultipleChoice = "multiple_choice"
	QuestionTypeShortAnswer    = "short_answer"
)

// Quiz review modes.
const (
	ReviewImmediate  = "immediate"
	ReviewAfterClose = "after_close"
	ReviewNever      = "never"
)

// FileStore stores question image attachments.
type FileStore interface {
	Save(ctx context.Context, key string, data []byte) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// QuestionOption is a single choice of a multiple-choice question.
type QuestionOption struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Position  int    `json:"position"`
	IsCorrect *bool  `json:"is_correct,omitempty"`
}

// Attachment is an image attached to a quiz question.
type Attachment struct {
	ID        string `json:"id"`
	FileName  string `json:"file_name"`
	MimeType  string `json:"mime_type"`
	FileSize  int    `json:"file_size"`
	CreatedAt string `json:"created_at"`
}

// Question is a multiple-choice question in a course question bank.
type Question struct {
	ID              string           `json:"id"`
	CourseID        string           `json:"course_id"`
	Prompt          string           `json:"prompt"`
	Points          int              `json:"points"`
	Type            string           `json:"type"`
	MultipleAnswers bool             `json:"multiple_answers"`
	PartialCredit   bool             `json:"partial_credit"`
	Options         []QuestionOption `json:"options"`
	Attachment      *Attachment      `json:"attachment,omitempty"`
	CreatedBy       string           `json:"created_by"`
	CreatedAt       string           `json:"created_at"`
	UpdatedAt       string           `json:"updated_at"`
}

// QuestionOptionInput is an option payload.
type QuestionOptionInput struct {
	Text      string `json:"text"`
	IsCorrect bool   `json:"is_correct"`
}

// QuestionInput is the payload for creating or replacing a question.
type QuestionInput struct {
	Prompt          string                `json:"prompt"`
	Points          int                   `json:"points"`
	Type            string                `json:"type"`
	MultipleAnswers bool                  `json:"multiple_answers"`
	PartialCredit   bool                  `json:"partial_credit"`
	Options         []QuestionOptionInput `json:"options"`
}

// Quiz is a multiple-choice quiz summary.
type Quiz struct {
	ID             string `json:"id"`
	CourseID       string `json:"course_id"`
	Title          string `json:"title"`
	Description    string `json:"description"`
	DueAt          string `json:"due_at"`
	MaxAttempts    int    `json:"max_attempts"`
	ReviewMode     string `json:"review_mode"`
	PassScore      int    `json:"pass_score"`
	QuestionCount  int    `json:"question_count"`
	MaxScore       int    `json:"max_score"`
	CanManage      bool   `json:"can_manage"`
	MyAttemptsUsed int    `json:"my_attempts_used"`
	CreatedBy      string `json:"created_by"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

// QuizQuestion is a question as attached to a quiz. Options omit IsCorrect for
// students because the service strips it unless the caller can manage the quiz.
type QuizQuestion struct {
	ID              string           `json:"id"`
	Prompt          string           `json:"prompt"`
	Points          int              `json:"points"`
	Type            string           `json:"type"`
	MultipleAnswers bool             `json:"multiple_answers"`
	PartialCredit   bool             `json:"partial_credit"`
	Position        int              `json:"position"`
	Options         []QuestionOption `json:"options"`
	Attachment      *Attachment      `json:"attachment,omitempty"`
}

// QuizDetail is a quiz with its ordered questions.
type QuizDetail struct {
	Quiz
	Questions []QuizQuestion `json:"questions"`
}

// CreateQuizInput is the payload for creating a quiz.
type CreateQuizInput struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	DueAt       string `json:"due_at"`
	MaxAttempts int    `json:"max_attempts"`
	ReviewMode  string `json:"review_mode"`
	PassScore   int    `json:"pass_score"`
}

// UpdateQuizInput is the payload for updating a quiz.
type UpdateQuizInput struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	DueAt       *string `json:"due_at"`
	MaxAttempts *int    `json:"max_attempts"`
	ReviewMode  *string `json:"review_mode"`
	PassScore   *int    `json:"pass_score"`
}

// SetQuestionsInput is the payload for selecting quiz questions.
type SetQuestionsInput struct {
	QuestionIDs []string `json:"question_ids"`
}

// AttemptAnswer is a graded answer stored with an attempt.
type AttemptAnswer struct {
	QuestionID        string   `json:"question_id"`
	SelectedOptionIDs []string `json:"selected_option_ids"`
	CorrectOptionIDs  []string `json:"correct_option_ids"`
	Points            int      `json:"points"`
	AwardedPoints     int      `json:"awarded_points"`
}

// Attempt is a quiz attempt summary.
type Attempt struct {
	ID          string          `json:"id"`
	QuizID      string          `json:"quiz_id"`
	UserID      string          `json:"user_id"`
	SubmittedAt string          `json:"submitted_at"`
	Score       int             `json:"score"`
	MaxScore    int             `json:"max_score"`
	Passed      bool            `json:"passed"`
	Email       string          `json:"email,omitempty"`
	DisplayName string          `json:"display_name,omitempty"`
	Answers     []AttemptAnswer `json:"answers,omitempty"`
}

// SubmitAttemptInput is the payload for submitting answers.
type SubmitAttemptInput struct {
	Answers map[string][]string `json:"answers"`
}

// Service implements question bank, quiz and attempt operations.
type Service struct {
	db          *database.DB
	repo        *repository
	courses     courseaccess.Checker
	users       directory.Users
	audit       audit.Recorder
	notifier    notify.Notifier
	files       FileStore
	groupAccess groupaccess.Checker
	now         func() time.Time
}

// SetNotifier configures optional user notifications.
func (s *Service) SetNotifier(notifier notify.Notifier) {
	if notifier != nil {
		s.notifier = notifier
	}
}

// SetGroupAccess configures group-based access restrictions.
func (s *Service) SetGroupAccess(checker groupaccess.Checker) {
	if checker != nil {
		s.groupAccess = checker
	}
}
