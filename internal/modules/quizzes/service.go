package quizzes

import (
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
)

// NewService returns a quizzes service.
func NewService(db *database.DB, courses courseaccess.Checker, users directory.Users, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{
		db:      db,
		repo:    newRepository(db),
		courses: courses,
		users:   users,
		audit:   recorder,
		now:     time.Now,
	}
}

func boolPtr(value bool) *bool { return &value }

func isCorrectOption(opt QuestionOption) bool {
	return opt.IsCorrect != nil && *opt.IsCorrect
}

func toIntBool(value bool) int {
	if value {
		return 1
	}
	return 0
}
