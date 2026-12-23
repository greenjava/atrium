package reports

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

type fakeSource struct{ data CourseData }

func (f fakeSource) CourseData(context.Context, auth.Principal, string) (CourseData, error) {
	return f.data, nil
}

type captureAudit struct{ events []audit.Event }

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

func TestCourseReportAndCSV(t *testing.T) {
	checker := checkerFunc(func(_ context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
		if courseID != "course1" {
			return courseaccess.CourseRef{}, courseaccess.ErrNotFound
		}
		return courseaccess.CourseRef{ID: courseID, Title: "Biology", CanManage: p.UserID == "teacher"}, nil
	})
	rec := &captureAudit{}
	source := fakeSource{data: CourseData{
		CourseTitle: "Biology",
		Items: []ItemColumn{
			{Key: "assignment:a1", Title: "Lab", MaxScore: 20},
			{Key: "quiz:q1", Title: "Quiz 1", MaxScore: 10},
		},
		Students: []StudentData{
			{UserID: "s1", Email: "s1@example.com", DisplayName: "Student One", Scores: map[string]int{"assignment:a1": 15, "quiz:q1": 8, "ignored": 99}},
			{UserID: "s2", Email: "s2@example.com", DisplayName: "Student Two", Scores: map[string]int{"assignment:a1": 20}},
		},
		Assignments: []AssignmentData{
			{ID: "a1", Title: "Lab", DueAt: "2026-02-01T10:00:00Z", MaxScore: 20, Submitted: 2, Graded: 1},
		},
		Quizzes: []QuizData{
			{ID: "q1", Title: "Quiz 1", MaxScore: 10, Attempts: 2, AverageScore: 7.5, Passed: 1},
		},
	}}
	svc := NewService(checker, source, rec)
	teacher := testutil.Principal("teacher", "org1", authz.RoleTeacher)
	student := testutil.Principal("student", "org1", authz.RoleStudent)

	if _, err := svc.CourseReport(context.Background(), student, "course1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if _, err := svc.CourseReport(context.Background(), teacher, "missing"); !errors.Is(err, courseaccess.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	report, err := svc.CourseReport(context.Background(), teacher, "course1")
	if err != nil {
		t.Fatalf("CourseReport: %v", err)
	}
	if report.CourseTitle != "Biology" || len(report.Students) != 2 || report.Summary.StudentCount != 2 ||
		report.Summary.AssignmentCount != 1 || report.Summary.QuizCount != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	s1 := report.Students[0]
	if s1.TotalEarned != 23 || s1.TotalMax != 30 || s1.Percentage != 76.67 {
		t.Fatalf("unexpected student row: %+v", s1)
	}
	if _, ok := s1.Scores["ignored"]; ok {
		t.Fatalf("unknown item should be ignored: %+v", s1.Scores)
	}
	if report.Summary.AveragePercentage != 71.67 || report.Assignments[0].SubmissionRate != 100 ||
		report.Quizzes[0].AverageScore != 7.5 || report.Quizzes[0].Passed != 1 {
		t.Fatalf("unexpected aggregates: %+v", report)
	}
	raw, err := svc.CourseCSV(context.Background(), teacher, "course1")
	if err != nil {
		t.Fatalf("CourseCSV: %v", err)
	}
	csvText := string(raw)
	for _, want := range []string{
		"user_id,email,display_name,Lab,Quiz 1,total_earned,total_max,percentage",
		"s1,s1@example.com,Student One,15,8,23,30,76.67",
		"s2,s2@example.com,Student Two,20,,20,30,66.67",
	} {
		if !strings.Contains(csvText, want) {
			t.Errorf("CSV missing %q:\n%s", want, csvText)
		}
	}
	if len(rec.events) != 1 || rec.events[0].Action != "report.exported" {
		t.Fatalf("expected report.exported audit event: %+v", rec.events)
	}
	// A manager error from the source is propagated.
	sourceError := NewService(checker, sourceFunc(func() (CourseData, error) {
		return CourseData{}, errors.New("source failed")
	}), nil)
	if _, err := sourceError.CourseReport(context.Background(), teacher, "course1"); err == nil {
		t.Fatal("expected source error")
	}
}

type sourceFunc func() (CourseData, error)

func (f sourceFunc) CourseData(context.Context, auth.Principal, string) (CourseData, error) {
	return f()
}
