package gradebook

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type checkerFunc func(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error)

func (f checkerFunc) CheckAccess(ctx context.Context, p auth.Principal, courseID string) (courseaccess.CourseRef, error) {
	return f(ctx, p, courseID)
}

type fakeRoster struct {
	students []StudentRef
}

func (f fakeRoster) ListStudents(context.Context, auth.Principal, string) ([]StudentRef, error) {
	return f.students, nil
}

type fakeSource struct {
	items []SourceItem
}

func (f fakeSource) CourseItems(context.Context, string) ([]SourceItem, error) {
	return f.items, nil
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
	roster := fakeRoster{students: []StudentRef{
		{UserID: "student", Email: "student@example.com", DisplayName: "Student"},
		{UserID: "student2", Email: "student2@example.com", DisplayName: "Student Two"},
	}}
	assignments := fakeSource{items: []SourceItem{{
		Key: "assignment:a1", Type: "assignment", Title: "Essay", MaxScore: 20,
		Grades: map[string]int{"student": 15},
	}}}
	quizzes := fakeSource{items: []SourceItem{{
		Key: "quiz:q1", Type: "quiz", Title: "QCM", MaxScore: 5,
		Grades: map[string]int{"student": 5, "student2": 3},
	}}}
	recorder := &captureAudit{}
	svc := NewService(db, checker, roster, assignments, quizzes, recorder)
	svc.now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
	return &env{
		svc:      svc,
		recorder: recorder,
		teacher:  testutil.Principal("teacher", "org1", authz.RoleTeacher),
		student:  testutil.Principal("student", "org1", authz.RoleStudent),
		student2: testutil.Principal("student2", "org1", authz.RoleStudent),
		outsider: testutil.Principal("outsider", "org1", authz.RoleStudent),
	}
}

func TestGradebookAggregationAndAccess(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	item, err := e.svc.CreateItem(ctx, e.teacher, "course1", CreateItemInput{Title: " Participation ", MaxScore: 10})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}
	if item.Key != "manual:"+item.ManualID || item.Type != "manual" || item.Editable != true ||
		item.Title != "Participation" || item.MaxScore != 10 {
		t.Fatalf("unexpected item: %+v", item)
	}
	if _, err := e.svc.SetGrade(ctx, e.teacher, item.ManualID, "student", SetGradeInput{Grade: 8, Feedback: "Good"}); err != nil {
		t.Fatalf("SetGrade: %v", err)
	}

	book, err := e.svc.Get(ctx, e.teacher, "course1")
	if err != nil {
		t.Fatalf("Get manager: %v", err)
	}
	if !book.CanManage || len(book.Items) != 3 {
		t.Fatalf("unexpected book: %+v", book)
	}
	keys := map[string]bool{}
	for _, it := range book.Items {
		keys[it.Key] = true
	}
	for _, want := range []string{item.Key, "assignment:a1", "quiz:q1"} {
		if !keys[want] {
			t.Errorf("missing item %q", want)
		}
	}
	if len(book.Rows) != 2 {
		t.Fatalf("expected 2 student rows: %+v", book.Rows)
	}
	rows := map[string]Row{}
	for _, row := range book.Rows {
		rows[row.UserID] = row
	}
	studentRow := rows["student"]
	if studentRow.Scores[item.Key] != 8 || studentRow.Scores["assignment:a1"] != 15 || studentRow.Scores["quiz:q1"] != 5 {
		t.Fatalf("unexpected student scores: %+v", studentRow)
	}
	if studentRow.TotalEarned != 28 || studentRow.TotalMax != 35 || studentRow.Feedbacks[item.Key] != "Good" {
		t.Fatalf("unexpected student totals: %+v", studentRow)
	}
	student2Row := rows["student2"]
	if student2Row.Scores["quiz:q1"] != 3 || student2Row.TotalEarned != 3 || student2Row.TotalMax != 5 {
		t.Fatalf("unexpected student2 row: %+v", student2Row)
	}

	studentBook, err := e.svc.Get(ctx, e.student, "course1")
	if err != nil {
		t.Fatalf("Get student: %v", err)
	}
	if studentBook.CanManage || len(studentBook.Rows) != 1 || studentBook.Rows[0].UserID != "student" {
		t.Fatalf("student should only see own row: %+v", studentBook)
	}
	if _, err := e.svc.Get(ctx, e.outsider, "course1"); !errors.Is(err, courseaccess.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
}

func TestManualGradeItemsLifecycleAndValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	if _, err := e.svc.CreateItem(ctx, e.student, "course1", CreateItemInput{Title: "No", MaxScore: 10}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	_, err := e.svc.CreateItem(ctx, e.teacher, "course1", CreateItemInput{Title: " ", MaxScore: 0})
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields["title"] == "" || validation.Fields["max_score"] == "" {
		t.Fatalf("expected validation errors, got %v", err)
	}
	if _, err := e.svc.CreateItem(ctx, e.teacher, "missing", CreateItemInput{Title: "T", MaxScore: 10}); !errors.Is(err, courseaccess.ErrNotFound) {
		t.Fatalf("expected course not found, got %v", err)
	}

	item, err := e.svc.CreateItem(ctx, e.teacher, "course1", CreateItemInput{Title: "Oral", MaxScore: 20})
	if err != nil {
		t.Fatal(err)
	}
	title := "Oral exam"
	score := 30
	updated, err := e.svc.UpdateItem(ctx, e.teacher, item.ManualID, UpdateItemInput{Title: &title, MaxScore: &score})
	if err != nil {
		t.Fatalf("UpdateItem: %v", err)
	}
	if updated.Title != "Oral exam" || updated.MaxScore != 30 {
		t.Fatalf("unexpected update: %+v", updated)
	}
	if _, err := e.svc.UpdateItem(ctx, e.student, item.ManualID, UpdateItemInput{Title: &title}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden update, got %v", err)
	}
	if _, err := e.svc.UpdateItem(ctx, e.teacher, item.ManualID, UpdateItemInput{MaxScore: new(int)}); err == nil {
		t.Fatal("expected max_score validation error")
	}
	if _, err := e.svc.UpdateItem(ctx, e.teacher, "missing", UpdateItemInput{Title: &title}); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("expected ErrItemNotFound, got %v", err)
	}

	// SetGrade validations.
	for _, tc := range []struct {
		name  string
		user  string
		input SetGradeInput
		want  error
	}{
		{"too high", "student", SetGradeInput{Grade: 31}, nil},
		{"negative", "student", SetGradeInput{Grade: -1}, nil},
		{"feedback too long", "student", SetGradeInput{Grade: 10, Feedback: strings.Repeat("x", 5001)}, nil},
		{"unknown student", "missing", SetGradeInput{Grade: 10}, ErrStudentNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := e.svc.SetGrade(ctx, e.teacher, item.ManualID, tc.user, tc.input)
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			if tc.want == nil && err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
	if _, err := e.svc.SetGrade(ctx, e.student, item.ManualID, "student", SetGradeInput{Grade: 10}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	if _, err := e.svc.SetGrade(ctx, e.teacher, item.ManualID, "student", SetGradeInput{Grade: 18, Feedback: " Nice "}); err != nil {
		t.Fatalf("SetGrade: %v", err)
	}
	second, err := e.svc.SetGrade(ctx, e.teacher, item.ManualID, "student", SetGradeInput{Grade: 19})
	if err != nil || second.Grade != 19 || second.Feedback != "" {
		t.Fatalf("upsert grade failed: %+v err=%v", second, err)
	}

	if err := e.svc.DeleteItem(ctx, e.student, item.ManualID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden delete, got %v", err)
	}
	if err := e.svc.DeleteItem(ctx, e.teacher, item.ManualID); err != nil {
		t.Fatalf("DeleteItem: %v", err)
	}
	if err := e.svc.DeleteItem(ctx, e.teacher, item.ManualID); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("expected ErrItemNotFound, got %v", err)
	}
	actions := map[string]bool{}
	for _, event := range e.recorder.events {
		actions[event.Action] = true
	}
	for _, want := range []string{
		"gradebook.item.created", "gradebook.item.updated",
		"gradebook.grade.updated", "gradebook.item.deleted",
	} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}

func TestWeightedCategories(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	manual, err := e.svc.CreateItem(ctx, e.teacher, "course1", CreateItemInput{Title: "Participation", MaxScore: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetGrade(ctx, e.teacher, manual.ManualID, "student", SetGradeInput{Grade: 8}); err != nil {
		t.Fatal(err)
	}
	plain, err := e.svc.Get(ctx, e.teacher, "course1")
	if err != nil {
		t.Fatal(err)
	}
	if plain.Weighted || len(plain.Categories) != 0 {
		t.Fatalf("expected unweighted gradebook: %+v", plain)
	}
	for _, row := range plain.Rows {
		if row.UserID == "student" && row.Percentage != 80 {
			t.Fatalf("unweighted percentage = %v", row.Percentage)
		}
	}

	if _, err := e.svc.CreateCategory(ctx, e.student, "course1", CategoryInput{Title: "Tests", Weight: 40}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student create category: expected forbidden, got %v", err)
	}
	tests, err := e.svc.CreateCategory(ctx, e.teacher, "course1", CategoryInput{Title: " Tests ", Weight: 40})
	if err != nil {
		t.Fatalf("CreateCategory tests: %v", err)
	}
	if tests.Title != "Tests" || tests.Weight != 40 || tests.Position != 1 {
		t.Fatalf("unexpected category: %+v", tests)
	}
	participation, err := e.svc.CreateCategory(ctx, e.teacher, "course1", CategoryInput{Title: "Participation", Weight: 60})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateCategory(ctx, e.teacher, "course1", CategoryInput{Title: "Too heavy", Weight: 1}); err == nil {
		t.Fatal("expected total weight validation error")
	}
	for _, tc := range []CategoryInput{{Title: "", Weight: 10}, {Title: "X", Weight: 0}, {Title: "X", Weight: 101}} {
		if _, err := e.svc.CreateCategory(ctx, e.teacher, "course1", tc); err == nil {
			t.Errorf("expected validation error for %+v", tc)
		}
	}

	if _, err := e.svc.SetCategoryItems(ctx, e.teacher, tests.ID, SetCategoryItemsInput{
		ItemKeys: []string{"assignment:a1", "quiz:q1", "assignment:a1"},
	}); err != nil {
		t.Fatalf("SetCategoryItems tests: %v", err)
	}
	if _, err := e.svc.SetCategoryItems(ctx, e.teacher, participation.ID, SetCategoryItemsInput{
		ItemKeys: []string{manual.Key},
	}); err != nil {
		t.Fatalf("SetCategoryItems participation: %v", err)
	}
	if _, err := e.svc.SetCategoryItems(ctx, e.teacher, participation.ID, SetCategoryItemsInput{
		ItemKeys: []string{"missing:item"},
	}); err == nil {
		t.Fatal("expected unknown item validation error")
	}
	if _, err := e.svc.SetCategoryItems(ctx, e.student, participation.ID, SetCategoryItemsInput{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}

	book, err := e.svc.Get(ctx, e.teacher, "course1")
	if err != nil {
		t.Fatal(err)
	}
	if !book.Weighted || len(book.Categories) != 2 {
		t.Fatalf("unexpected weighted book: %+v", book)
	}
	rows := map[string]Row{}
	for _, row := range book.Rows {
		rows[row.UserID] = row
	}
	student := rows["student"]
	if student.Percentage != 80 || student.CategoryPercentages[tests.ID] != 80 ||
		student.CategoryPercentages[participation.ID] != 80 || student.TotalEarned != 28 {
		t.Fatalf("unexpected weighted student row: %+v", student)
	}
	student2 := rows["student2"]
	if student2.Percentage != 60 || len(student2.CategoryPercentages) != 1 ||
		student2.CategoryPercentages[tests.ID] != 60 {
		t.Fatalf("unexpected weighted student2 row: %+v", student2)
	}
	studentBook, err := e.svc.Get(ctx, e.student, "course1")
	if err != nil || !studentBook.Weighted || studentBook.Rows[0].Percentage != 80 {
		t.Fatalf("student weighted view: %+v err=%v", studentBook, err)
	}

	fifty := 50
	if updated, err := e.svc.UpdateCategory(ctx, e.teacher, participation.ID, UpdateCategoryInput{Weight: &fifty}); err != nil || updated.Weight != 50 {
		t.Fatalf("UpdateCategory participation: %+v err=%v", updated, err)
	}
	newWeight := 50
	updated, err := e.svc.UpdateCategory(ctx, e.teacher, tests.ID, UpdateCategoryInput{Weight: &newWeight})
	if err != nil || updated.Weight != 50 {
		t.Fatalf("UpdateCategory: %+v err=%v", updated, err)
	}
	tooHigh := 51
	if _, err := e.svc.UpdateCategory(ctx, e.teacher, tests.ID, UpdateCategoryInput{Weight: &tooHigh}); err == nil {
		t.Fatal("expected total weight validation error on update")
	}
	if err := e.svc.DeleteCategory(ctx, e.teacher, participation.ID); err != nil {
		t.Fatalf("DeleteCategory: %v", err)
	}
	if err := e.svc.DeleteCategory(ctx, e.teacher, participation.ID); !errors.Is(err, ErrCategoryNotFound) {
		t.Fatalf("expected ErrCategoryNotFound, got %v", err)
	}
	// Deleting a manual item removes its category assignment.
	manualCategory, err := e.svc.CreateCategory(ctx, e.teacher, "course1", CategoryInput{Title: "Manual", Weight: 50})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetCategoryItems(ctx, e.teacher, manualCategory.ID, SetCategoryItemsInput{ItemKeys: []string{manual.Key}}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteItem(ctx, e.teacher, manual.ManualID); err != nil {
		t.Fatal(err)
	}
	reloaded, err := e.svc.Get(ctx, e.teacher, "course1")
	if err != nil {
		t.Fatal(err)
	}
	for _, cat := range reloaded.Categories {
		if cat.ID == manualCategory.ID && len(cat.ItemKeys) != 0 {
			t.Fatalf("deleted manual item should be detached: %+v", cat.ItemKeys)
		}
	}
	actions := map[string]bool{}
	for _, event := range e.recorder.events {
		actions[event.Action] = true
	}
	for _, want := range []string{
		"gradebook.category.created", "gradebook.category.updated",
		"gradebook.category.deleted", "gradebook.category.items.updated",
	} {
		if !actions[want] {
			t.Errorf("missing audit event %q", want)
		}
	}
}
