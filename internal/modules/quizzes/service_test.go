package quizzes

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

type fakeUsers struct {
	users map[string]directory.UserRef
}

func (f fakeUsers) FindByEmail(_ context.Context, email string) (directory.UserRef, error) {
	for _, u := range f.users {
		if u.Email == email {
			return u, nil
		}
	}
	return directory.UserRef{}, directory.ErrUserNotFound
}

func (f fakeUsers) ByIDs(_ context.Context, ids []string) (map[string]directory.UserRef, error) {
	out := map[string]directory.UserRef{}
	for _, id := range ids {
		if u, ok := f.users[id]; ok {
			out[id] = u
		}
	}
	return out, nil
}

type captureAudit struct {
	events []audit.Event
}

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

type env struct {
	svc      *Service
	recorder *captureAudit
	teacher  auth.Principal
	student  auth.Principal
	student2 auth.Principal
	outsider auth.Principal
	now      *time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db := testutil.DB(t, append([]database.Migration{
		{Module: "courses", Version: 1, Name: "stub", SQL: `CREATE TABLE courses (id TEXT PRIMARY KEY);`},
	}, Migrations()...)...)
	if _, err := db.ExecContext(context.Background(), db.Rebind(`INSERT INTO courses (id) VALUES (?)`), "course1"); err != nil {
		t.Fatal(err)
	}
	checker := checkerFunc(func(_ context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
		if courseID != "course1" {
			return courseaccess.CourseRef{}, courseaccess.ErrNotFound
		}
		switch p.UserID {
		case "teacher":
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Course", CanManage: true}, nil
		case "student", "student2":
			return courseaccess.CourseRef{ID: courseID, OrgID: "org1", Title: "Course", Enrolled: true}, nil
		default:
			return courseaccess.CourseRef{}, courseaccess.ErrForbidden
		}
	})
	users := fakeUsers{users: map[string]directory.UserRef{
		"teacher":  {ID: "teacher", Email: "teacher@example.com", DisplayName: "Teacher"},
		"student":  {ID: "student", Email: "student@example.com", DisplayName: "Student"},
		"student2": {ID: "student2", Email: "student2@example.com", DisplayName: "Student Two"},
	}}
	recorder := &captureAudit{}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc := NewService(db, checker, users, recorder)
	svc.now = func() time.Time { return now }
	return &env{
		svc:      svc,
		recorder: recorder,
		teacher:  testutil.Principal("teacher", "org1", authz.RoleTeacher),
		student:  testutil.Principal("student", "org1", authz.RoleStudent),
		student2: testutil.Principal("student2", "org1", authz.RoleStudent),
		outsider: testutil.Principal("outsider", "org1", authz.RoleStudent),
		now:      &now,
	}
}

func singleQuestionInput(prompt string) QuestionInput {
	return QuestionInput{
		Prompt:          prompt,
		MultipleAnswers: false,
		Options: []QuestionOptionInput{
			{Text: "Correct", IsCorrect: true},
			{Text: "Wrong", IsCorrect: false},
		},
	}
}

func TestQuestionBankValidationAndLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	if _, err := e.svc.ListQuestions(ctx, e.student, "course1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student list questions: %v", err)
	}
	if _, err := e.svc.CreateQuestion(ctx, e.student, "course1", singleQuestionInput("Q")); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student create question: %v", err)
	}
	if _, err := e.svc.ListQuestions(ctx, e.teacher, "missing"); !errors.Is(err, courseaccess.ErrNotFound) {
		t.Fatalf("expected course not found: %v", err)
	}

	invalid := []struct {
		name  string
		input QuestionInput
		field string
	}{
		{"empty prompt", QuestionInput{Prompt: " ", Options: []QuestionOptionInput{{Text: "A", IsCorrect: true}, {Text: "B"}}}, "prompt"},
		{"bad points", QuestionInput{Prompt: "Q", Points: 101, Options: []QuestionOptionInput{{Text: "A", IsCorrect: true}, {Text: "B"}}}, "points"},
		{"too few options", QuestionInput{Prompt: "Q", Options: []QuestionOptionInput{{Text: "A", IsCorrect: true}}}, "options"},
		{"duplicate option", QuestionInput{Prompt: "Q", Options: []QuestionOptionInput{{Text: "A", IsCorrect: true}, {Text: " a "}}}, "options"},
		{"single two correct", QuestionInput{Prompt: "Q", Options: []QuestionOptionInput{{Text: "A", IsCorrect: true}, {Text: "B", IsCorrect: true}}}, "options"},
		{"single no correct", QuestionInput{Prompt: "Q", Options: []QuestionOptionInput{{Text: "A"}, {Text: "B"}}}, "options"},
		{"multiple no correct", QuestionInput{Prompt: "Q", MultipleAnswers: true, Options: []QuestionOptionInput{{Text: "A"}, {Text: "B"}}}, "options"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", tc.input)
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Fields[tc.field] == "" {
				t.Fatalf("expected validation on %s, got %v", tc.field, err)
			}
		})
	}

	created, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", QuestionInput{
		Prompt: "  What is 2+2?  ",
		Options: []QuestionOptionInput{
			{Text: " 4 ", IsCorrect: true},
			{Text: "5", IsCorrect: false},
		},
	})
	if err != nil {
		t.Fatalf("CreateQuestion: %v", err)
	}
	if created.Prompt != "What is 2+2?" || created.Points != 1 || created.MultipleAnswers || len(created.Options) != 2 {
		t.Fatalf("unexpected question: %+v", created)
	}
	optionIDs := map[string]bool{}
	for i, opt := range created.Options {
		if opt.ID == "" || opt.Position != i+1 || opt.IsCorrect == nil {
			t.Fatalf("unexpected option: %+v", opt)
		}
		optionIDs[opt.ID] = true
	}

	list, err := e.svc.ListQuestions(ctx, e.teacher, "course1")
	if err != nil {
		t.Fatalf("ListQuestions: %v", err)
	}
	if len(list) != 1 || len(list[0].Options) != 2 {
		t.Fatalf("unexpected list: %+v", list)
	}

	updated, err := e.svc.UpdateQuestion(ctx, e.teacher, created.ID, QuestionInput{
		Prompt: "Select even numbers", Points: 3, MultipleAnswers: true,
		Options: []QuestionOptionInput{
			{Text: "2", IsCorrect: true},
			{Text: "3", IsCorrect: false},
			{Text: "4", IsCorrect: true},
		},
	})
	if err != nil {
		t.Fatalf("UpdateQuestion: %v", err)
	}
	if updated.Prompt != "Select even numbers" || updated.Points != 3 || !updated.MultipleAnswers || len(updated.Options) != 3 {
		t.Fatalf("unexpected updated question: %+v", updated)
	}
	for _, opt := range updated.Options {
		if optionIDs[opt.ID] {
			t.Fatalf("option ids should be regenerated on update: %s", opt.ID)
		}
	}
	if _, err := e.svc.UpdateQuestion(ctx, e.student, created.ID, singleQuestionInput("No")); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden update: %v", err)
	}
	if _, err := e.svc.UpdateQuestion(ctx, e.teacher, "missing", singleQuestionInput("No")); !errors.Is(err, ErrQuestionNotFound) {
		t.Fatalf("expected ErrQuestionNotFound: %v", err)
	}

	actions := map[string]bool{}
	for _, event := range e.recorder.events {
		actions[event.Action] = true
	}
	for _, want := range []string{"question.created", "question.updated"} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}

	// A question used by a quiz cannot be deleted.
	quiz, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{Title: "Quiz"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, quiz.ID, SetQuestionsInput{QuestionIDs: []string{created.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteQuestion(ctx, e.teacher, created.ID); !errors.Is(err, ErrQuestionInUse) {
		t.Fatalf("expected ErrQuestionInUse, got %v", err)
	}
	if err := e.svc.DeleteQuestion(ctx, e.student, created.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if err := e.svc.DeleteQuiz(ctx, e.teacher, quiz.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteQuestion(ctx, e.teacher, created.ID); err != nil {
		t.Fatalf("DeleteQuestion after quiz deletion: %v", err)
	}
	if _, err := e.svc.ListQuestions(ctx, e.teacher, "course1"); err != nil {
		t.Fatal(err)
	}
	final, err := e.svc.ListQuestions(ctx, e.teacher, "course1")
	if err != nil || len(final) != 0 {
		t.Fatalf("expected empty bank: %+v err=%v", final, err)
	}
}

func TestQuizCRUDAndQuestionSelection(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	if _, err := e.svc.CreateQuiz(ctx, e.student, "course1", CreateQuizInput{Title: "No"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	_, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{
		Title: " ", Description: strings.Repeat("d", 5001), DueAt: "tomorrow", MaxAttempts: 21,
	})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	for _, field := range []string{"title", "description", "due_at", "max_attempts"} {
		if validation.Fields[field] == "" {
			t.Errorf("missing field error %q", field)
		}
	}

	quiz, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{
		Title: " Unit 1 ", Description: " Basics ", DueAt: "2026-12-31T12:00:00+01:00",
	})
	if err != nil {
		t.Fatalf("CreateQuiz: %v", err)
	}
	if quiz.Title != "Unit 1" || quiz.DueAt != "2026-12-31T11:00:00Z" || quiz.MaxAttempts != 1 || !quiz.CanManage {
		t.Fatalf("unexpected quiz: %+v", quiz)
	}

	q1, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", singleQuestionInput("Q1"))
	if err != nil {
		t.Fatal(err)
	}
	q2, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", QuestionInput{
		Prompt: "Q2", Points: 4, MultipleAnswers: true,
		Options: []QuestionOptionInput{{Text: "A", IsCorrect: true}, {Text: "B", IsCorrect: true}, {Text: "C"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, bad := range []SetQuestionsInput{
		{QuestionIDs: []string{q1.ID, q1.ID}},
		{QuestionIDs: []string{"missing"}},
	} {
		if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, quiz.ID, bad); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.student, quiz.ID, SetQuestionsInput{QuestionIDs: []string{q1.ID}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden: %v", err)
	}

	detail, err := e.svc.SetQuizQuestions(ctx, e.teacher, quiz.ID, SetQuestionsInput{QuestionIDs: []string{q2.ID, q1.ID}})
	if err != nil {
		t.Fatalf("SetQuizQuestions: %v", err)
	}
	if len(detail.Questions) != 2 || detail.Questions[0].ID != q2.ID || detail.Questions[0].Position != 1 || detail.Questions[1].ID != q1.ID {
		t.Fatalf("unexpected quiz questions: %+v", detail.Questions)
	}
	if detail.QuestionCount != 2 || detail.MaxScore != 5 {
		t.Fatalf("unexpected counts: %+v", detail.Quiz)
	}
	for _, opt := range detail.Questions[0].Options {
		if opt.IsCorrect == nil {
			t.Fatalf("manager should see correctness flags: %+v", opt)
		}
	}

	studentDetail, err := e.svc.GetQuiz(ctx, e.student, quiz.ID)
	if err != nil {
		t.Fatalf("student GetQuiz: %v", err)
	}
	if studentDetail.CanManage || len(studentDetail.Questions) != 2 {
		t.Fatalf("unexpected student detail: %+v", studentDetail)
	}
	for _, q := range studentDetail.Questions {
		for _, opt := range q.Options {
			if opt.IsCorrect != nil {
				t.Fatalf("student must not see correctness: %+v", opt)
			}
		}
	}

	studentList, err := e.svc.ListQuizzes(ctx, e.student, "course1")
	if err != nil {
		t.Fatalf("ListQuizzes: %v", err)
	}
	if len(studentList) != 1 || studentList[0].CanManage || studentList[0].QuestionCount != 2 ||
		studentList[0].MaxScore != 5 || studentList[0].MyAttemptsUsed != 0 {
		t.Fatalf("unexpected student quiz list: %+v", studentList)
	}
	if _, err := e.svc.ListQuizzes(ctx, e.outsider, "course1"); !errors.Is(err, courseaccess.ErrForbidden) {
		t.Fatalf("expected forbidden: %v", err)
	}
	if _, err := e.svc.GetQuiz(ctx, e.teacher, "missing"); !errors.Is(err, ErrQuizNotFound) {
		t.Fatalf("expected ErrQuizNotFound: %v", err)
	}

	title := "Updated"
	attempts := 3
	updated, err := e.svc.UpdateQuiz(ctx, e.teacher, quiz.ID, UpdateQuizInput{Title: &title, MaxAttempts: &attempts})
	if err != nil {
		t.Fatalf("UpdateQuiz: %v", err)
	}
	if updated.Title != "Updated" || updated.MaxAttempts != 3 {
		t.Fatalf("unexpected updated quiz: %+v", updated)
	}
	if _, err := e.svc.UpdateQuiz(ctx, e.student, quiz.ID, UpdateQuizInput{Title: &title}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden: %v", err)
	}
	badMax := 0
	if _, err := e.svc.UpdateQuiz(ctx, e.teacher, quiz.ID, UpdateQuizInput{MaxAttempts: &badMax}); err == nil {
		t.Fatal("expected max_attempts validation")
	}
	if err := e.svc.DeleteQuiz(ctx, e.student, quiz.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden: %v", err)
	}
	if err := e.svc.DeleteQuiz(ctx, e.teacher, quiz.ID); err != nil {
		t.Fatalf("DeleteQuiz: %v", err)
	}
	if _, err := e.svc.GetQuiz(ctx, e.teacher, quiz.ID); !errors.Is(err, ErrQuizNotFound) {
		t.Fatalf("expected ErrQuizNotFound: %v", err)
	}
}

func TestAttemptGradingAndAccess(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	quiz, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{Title: "Quiz", MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{}); !errors.Is(err, ErrQuizEmpty) {
		t.Fatalf("expected ErrQuizEmpty, got %v", err)
	}

	qSingle, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", QuestionInput{
		Prompt: "2+2?", Points: 2,
		Options: []QuestionOptionInput{{Text: "4", IsCorrect: true}, {Text: "5"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	qMulti, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", QuestionInput{
		Prompt: "Even numbers", Points: 3, MultipleAnswers: true,
		Options: []QuestionOptionInput{
			{Text: "2", IsCorrect: true},
			{Text: "3"},
			{Text: "4", IsCorrect: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, quiz.ID, SetQuestionsInput{
		QuestionIDs: []string{qSingle.ID, qMulti.ID},
	}); err != nil {
		t.Fatal(err)
	}

	aCorrect := qSingle.Options[0].ID
	aWrong := qSingle.Options[1].ID
	mCorrect1 := qMulti.Options[0].ID
	mWrong := qMulti.Options[1].ID
	mCorrect2 := qMulti.Options[2].ID

	if _, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{"unknown": {aCorrect}},
	}); err == nil {
		t.Fatal("expected unknown question validation error")
	}
	if _, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{qSingle.ID: {"missing"}},
	}); err == nil {
		t.Fatal("expected unknown option validation error")
	}

	first, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{
			qSingle.ID: {aCorrect},
			qMulti.ID:  {mCorrect2, mCorrect1, mCorrect1},
		},
	})
	if err != nil {
		t.Fatalf("SubmitAttempt correct: %v", err)
	}
	if first.Score != 5 || first.MaxScore != 5 || len(first.Answers) != 2 || first.DisplayName != "student" {
		t.Fatalf("unexpected attempt: %+v", first)
	}
	if first.Answers[0].AwardedPoints != 2 || first.Answers[0].Points != 2 || len(first.Answers[0].SelectedOptionIDs) != 1 {
		t.Fatalf("unexpected single answer: %+v", first.Answers[0])
	}
	if first.Answers[1].AwardedPoints != 3 || first.Answers[1].Points != 3 || len(first.Answers[1].SelectedOptionIDs) != 2 {
		t.Fatalf("unexpected multi answer: %+v", first.Answers[1])
	}

	// Partial multi-choice (one missing correct option) scores zero.
	*e.now = e.now.Add(time.Minute)
	second, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{qSingle.ID: {aWrong}, qMulti.ID: {mCorrect1, mWrong}},
	})
	if err != nil {
		t.Fatalf("SubmitAttempt wrong: %v", err)
	}
	if second.Score != 0 || second.MaxScore != 5 {
		t.Fatalf("unexpected wrong score: %+v", second)
	}
	// Unanswered questions score zero.
	if _, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{}); !errors.Is(err, ErrAttemptsExhausted) {
		t.Fatalf("expected ErrAttemptsExhausted, got %v", err)
	}

	list, err := e.svc.ListAttempts(ctx, e.student, quiz.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("student attempts: %+v err=%v", list, err)
	}
	teacherList, err := e.svc.ListAttempts(ctx, e.teacher, quiz.ID)
	if err != nil || len(teacherList) != 2 {
		t.Fatalf("teacher attempts: %+v err=%v", teacherList, err)
	}
	if teacherList[0].Email != "student@example.com" || teacherList[0].DisplayName != "Student" {
		t.Fatalf("teacher should see student info: %+v", teacherList[0])
	}
	if _, err := e.svc.ListAttempts(ctx, e.outsider, quiz.ID); !errors.Is(err, courseaccess.ErrForbidden) {
		t.Fatalf("expected forbidden: %v", err)
	}

	detail, err := e.svc.GetAttempt(ctx, e.student, first.ID)
	if err != nil || len(detail.Answers) != 2 {
		t.Fatalf("GetAttempt: %+v err=%v", detail, err)
	}
	if _, err := e.svc.GetAttempt(ctx, e.student2, first.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other student should not read attempt: %v", err)
	}
	if _, err := e.svc.GetAttempt(ctx, e.teacher, first.ID); err != nil {
		t.Fatalf("teacher GetAttempt: %v", err)
	}
	if _, err := e.svc.GetAttempt(ctx, e.teacher, "missing"); !errors.Is(err, ErrAttemptNotFound) {
		t.Fatalf("expected ErrAttemptNotFound: %v", err)
	}

	if _, err := e.svc.ListQuizzes(ctx, e.student, "course1"); err != nil {
		t.Fatal(err)
	}
	listQuizzes, _ := e.svc.ListQuizzes(ctx, e.student, "course1")
	if len(listQuizzes) != 1 || listQuizzes[0].MyAttemptsUsed != 2 {
		t.Fatalf("attempts used not reflected: %+v", listQuizzes)
	}

	// Closed quiz.
	closedDue := e.now.Add(-time.Hour).Format(time.RFC3339)
	closed, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{
		Title: "Closed", DueAt: closedDue, MaxAttempts: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, closed.ID, SetQuestionsInput{QuestionIDs: []string{qSingle.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SubmitAttempt(ctx, e.student, closed.ID, SubmitAttemptInput{}); !errors.Is(err, ErrQuizClosed) {
		t.Fatalf("expected ErrQuizClosed, got %v", err)
	}

	// Deleting the quiz cascades attempts.
	if err := e.svc.DeleteQuiz(ctx, e.teacher, quiz.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.GetAttempt(ctx, e.teacher, first.ID); !errors.Is(err, ErrAttemptNotFound) {
		t.Fatalf("attempt should be deleted with quiz: %v", err)
	}

	actions := map[string]bool{}
	for _, event := range e.recorder.events {
		actions[event.Action] = true
	}
	for _, want := range []string{
		"question.created", "quiz.created", "quiz.questions.updated",
		"quiz.attempt.submitted", "quiz.deleted",
	} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}

func TestAdvancedQuizFeatures(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	partialQ, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", QuestionInput{
		Prompt: "Select primes", Points: 4, MultipleAnswers: true, PartialCredit: true,
		Options: []QuestionOptionInput{
			{Text: "2", IsCorrect: true}, {Text: "3", IsCorrect: true}, {Text: "4", IsCorrect: false},
		},
	})
	if err != nil {
		t.Fatalf("create partial question: %v", err)
	}
	if !partialQ.PartialCredit || partialQ.Type != QuestionTypeMultipleChoice {
		t.Fatalf("unexpected question: %+v", partialQ)
	}
	quiz, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{
		Title: "Partial quiz", MaxAttempts: 3, PassScore: 3, ReviewMode: ReviewImmediate,
	})
	if err != nil {
		t.Fatalf("create quiz: %v", err)
	}
	if quiz.PassScore != 3 || quiz.ReviewMode != ReviewImmediate {
		t.Fatalf("unexpected quiz: %+v", quiz)
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, quiz.ID, SetQuestionsInput{QuestionIDs: []string{partialQ.ID}}); err != nil {
		t.Fatal(err)
	}
	var firstID, secondID string
	for _, opt := range partialQ.Options {
		if opt.Text == "2" {
			firstID = opt.ID
		}
		if opt.Text == "3" {
			secondID = opt.ID
		}
	}
	attempt, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{partialQ.ID: {firstID}},
	})
	if err != nil {
		t.Fatalf("partial attempt: %v", err)
	}
	if attempt.Score != 2 || attempt.MaxScore != 4 || attempt.Passed {
		t.Fatalf("expected partial score 2/4 not passed: %+v", attempt)
	}
	if len(attempt.Answers) != 1 || attempt.Answers[0].AwardedPoints != 2 {
		t.Fatalf("unexpected answers: %+v", attempt.Answers)
	}
	full, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{partialQ.ID: {firstID, secondID}},
	})
	if err != nil {
		t.Fatalf("full attempt: %v", err)
	}
	if full.Score != 4 || !full.Passed {
		t.Fatalf("expected full score and passed: %+v", full)
	}
	// Wrong option cancels a correct one under partial credit.
	wrongID := ""
	for _, opt := range partialQ.Options {
		if opt.Text == "4" {
			wrongID = opt.ID
		}
	}
	third, err := e.svc.SubmitAttempt(ctx, e.student, quiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{partialQ.ID: {firstID, wrongID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if third.Score != 0 || third.Passed {
		t.Fatalf("expected 0 with one right and one wrong: %+v", third)
	}

	// Short-answer question with case-insensitive matching.
	shortQ, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", QuestionInput{
		Prompt: "Capital of France?", Points: 2, Type: QuestionTypeShortAnswer,
		Options: []QuestionOptionInput{{Text: "Paris", IsCorrect: true}},
	})
	if err != nil {
		t.Fatalf("create short answer: %v", err)
	}
	if shortQ.Type != QuestionTypeShortAnswer || shortQ.MultipleAnswers || shortQ.PartialCredit {
		t.Fatalf("unexpected short answer question: %+v", shortQ)
	}
	shortQuiz, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{Title: "Short quiz", MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, shortQuiz.ID, SetQuestionsInput{QuestionIDs: []string{shortQ.ID}}); err != nil {
		t.Fatal(err)
	}
	shortAttempt, err := e.svc.SubmitAttempt(ctx, e.student, shortQuiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{shortQ.ID: {"  paris "}},
	})
	if err != nil {
		t.Fatalf("short attempt: %v", err)
	}
	if shortAttempt.Score != 2 || len(shortAttempt.Answers) != 1 ||
		shortAttempt.Answers[0].SelectedOptionIDs[0] != "paris" ||
		shortAttempt.Answers[0].CorrectOptionIDs[0] != "Paris" {
		t.Fatalf("unexpected short answer attempt: %+v", shortAttempt)
	}

	// Review mode "never" hides answers from students but not managers.
	neverQuiz, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{Title: "Never review", ReviewMode: ReviewNever})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, neverQuiz.ID, SetQuestionsInput{QuestionIDs: []string{shortQ.ID}}); err != nil {
		t.Fatal(err)
	}
	hidden, err := e.svc.SubmitAttempt(ctx, e.student, neverQuiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{shortQ.ID: {"Paris"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hidden.Answers != nil {
		t.Fatalf("student should not see answers: %+v", hidden.Answers)
	}
	studentGet, err := e.svc.GetAttempt(ctx, e.student, hidden.ID)
	if err != nil || studentGet.Answers != nil {
		t.Fatalf("student GetAttempt should hide answers: %+v err=%v", studentGet, err)
	}
	teacherGet, err := e.svc.GetAttempt(ctx, e.teacher, hidden.ID)
	if err != nil || len(teacherGet.Answers) != 1 {
		t.Fatalf("manager GetAttempt should include answers: %+v err=%v", teacherGet, err)
	}

	// Review mode "after_close" unlocks once the due date has passed.
	*e.now = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	future := e.now.Add(time.Hour).Format(time.RFC3339)
	closedQuiz, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{
		Title: "After close", DueAt: future, ReviewMode: ReviewAfterClose,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, closedQuiz.ID, SetQuestionsInput{QuestionIDs: []string{shortQ.ID}}); err != nil {
		t.Fatal(err)
	}
	closedAttempt, err := e.svc.SubmitAttempt(ctx, e.student, closedQuiz.ID, SubmitAttemptInput{
		Answers: map[string][]string{shortQ.ID: {"Paris"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if closedAttempt.Answers != nil {
		t.Fatal("answers should stay hidden before due date")
	}
	*e.now = e.now.Add(2 * time.Hour)
	unlocked, err := e.svc.GetAttempt(ctx, e.student, closedAttempt.ID)
	if err != nil || len(unlocked.Answers) != 1 {
		t.Fatalf("answers should unlock after close: %+v err=%v", unlocked, err)
	}

	for _, in := range []QuestionInput{
		{Prompt: "Bad", Type: "essay", Options: []QuestionOptionInput{{Text: "A", IsCorrect: true}}},
		{Prompt: "Bad", Type: QuestionTypeShortAnswer, Options: nil},
	} {
		if _, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", in); err == nil {
			t.Fatalf("expected validation error for %+v", in)
		}
	}
	for _, in := range []CreateQuizInput{
		{Title: "Bad review", ReviewMode: "sometimes"},
		{Title: "Bad pass", PassScore: -1},
	} {
		if _, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", in); err == nil {
			t.Fatalf("expected validation error for %+v", in)
		}
	}
}

type memoryStore struct{ files map[string][]byte }

func (m *memoryStore) Save(_ context.Context, key string, data []byte) error {
	m.files[key] = append([]byte(nil), data...)
	return nil
}

func (m *memoryStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := m.files[key]
	if !ok {
		return nil, errors.New("missing")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (m *memoryStore) Delete(_ context.Context, key string) error {
	delete(m.files, key)
	return nil
}

func TestQuestionAttachments(t *testing.T) {
	e := newEnv(t)
	store := &memoryStore{files: map[string][]byte{}}
	e.svc.SetFileStore(store)
	ctx := context.Background()
	q, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", singleQuestionInput("With image"))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := buf.Bytes()

	if _, err := e.svc.UploadQuestionAttachment(ctx, e.student, q.ID, "x.png", pngBytes); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student upload: expected forbidden, got %v", err)
	}
	if _, err := e.svc.UploadQuestionAttachment(ctx, e.teacher, q.ID, "x.txt", []byte("text")); err == nil {
		t.Fatal("expected invalid image validation error")
	}
	if _, err := e.svc.UploadQuestionAttachment(ctx, e.teacher, q.ID, "empty.png", nil); err == nil {
		t.Fatal("expected empty file validation error")
	}
	att, err := e.svc.UploadQuestionAttachment(ctx, e.teacher, q.ID, "diagram.png", pngBytes)
	if err != nil {
		t.Fatalf("upload attachment: %v", err)
	}
	if att.FileName != "diagram.png" || att.MimeType != "image/png" || att.FileSize != len(pngBytes) {
		t.Fatalf("unexpected attachment: %+v", att)
	}
	list, err := e.svc.ListQuestions(ctx, e.teacher, "course1")
	if err != nil || len(list) != 1 || list[0].Attachment == nil || list[0].Attachment.ID != att.ID {
		t.Fatalf("question list should include attachment: %+v err=%v", list, err)
	}
	gotAtt, reader, err := e.svc.GetQuestionAttachment(ctx, e.student, q.ID)
	if err != nil || gotAtt.ID != att.ID {
		t.Fatalf("student get attachment: %+v err=%v", gotAtt, err)
	}
	gotBytes, _ := io.ReadAll(reader)
	_ = reader.Close()
	if !bytes.Equal(gotBytes, pngBytes) {
		t.Fatal("attachment bytes mismatch")
	}
	if _, _, err := e.svc.GetQuestionAttachment(ctx, e.outsider, q.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("outsider get: expected forbidden, got %v", err)
	}
	quiz, err := e.svc.CreateQuiz(ctx, e.teacher, "course1", CreateQuizInput{Title: "Image quiz"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetQuizQuestions(ctx, e.teacher, quiz.ID, SetQuestionsInput{QuestionIDs: []string{q.ID}}); err != nil {
		t.Fatal(err)
	}
	detail, err := e.svc.GetQuiz(ctx, e.student, quiz.ID)
	if err != nil || len(detail.Questions) != 1 || detail.Questions[0].Attachment == nil || detail.Questions[0].Attachment.ID != att.ID {
		t.Fatalf("student quiz detail should include attachment: %+v err=%v", detail, err)
	}
	keys, err := e.svc.BackupFileKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0] != att.ID {
		t.Fatalf("BackupFileKeys: %v err=%v", keys, err)
	}
	// Replacing an attachment deletes the old object.
	firstID := att.ID
	replaced, err := e.svc.UploadQuestionAttachment(ctx, e.teacher, q.ID, "new.png", pngBytes)
	if err != nil || replaced.ID == firstID {
		t.Fatalf("replace attachment: %+v err=%v", replaced, err)
	}
	if _, ok := store.files[firstID]; ok {
		t.Fatal("old attachment should be deleted")
	}
	if err := e.svc.DeleteQuestionAttachment(ctx, e.student, q.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student delete: expected forbidden, got %v", err)
	}
	if err := e.svc.DeleteQuestionAttachment(ctx, e.teacher, q.ID); err != nil {
		t.Fatalf("DeleteQuestionAttachment: %v", err)
	}
	if err := e.svc.DeleteQuestionAttachment(ctx, e.teacher, q.ID); !errors.Is(err, ErrAttachmentNotFound) {
		t.Fatalf("expected ErrAttachmentNotFound, got %v", err)
	}
	if _, ok := store.files[replaced.ID]; ok {
		t.Fatal("deleted attachment content should be removed")
	}
	// Course cleanup and question deletion remove stored files.
	q2, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", singleQuestionInput("Cleanup"))
	if err != nil {
		t.Fatal(err)
	}
	att2, err := e.svc.UploadQuestionAttachment(ctx, e.teacher, q2.ID, "a.png", pngBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CleanupCourseFiles(ctx, "course1"); err != nil {
		t.Fatalf("CleanupCourseFiles: %v", err)
	}
	if _, ok := store.files[att2.ID]; ok {
		t.Fatal("course cleanup should remove attachment")
	}
	q3, err := e.svc.CreateQuestion(ctx, e.teacher, "course1", singleQuestionInput("Delete question"))
	if err != nil {
		t.Fatal(err)
	}
	att3, err := e.svc.UploadQuestionAttachment(ctx, e.teacher, q3.ID, "b.png", pngBytes)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteQuestion(ctx, e.teacher, q3.ID); err != nil {
		t.Fatalf("DeleteQuestion: %v", err)
	}
	if _, ok := store.files[att3.ID]; ok {
		t.Fatal("deleting question should remove attachment")
	}
	actions := map[string]bool{}
	for _, event := range e.recorder.events {
		actions[event.Action] = true
	}
	for _, want := range []string{"question.attachment.uploaded", "question.attachment.deleted"} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}
