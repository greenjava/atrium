// Package gradebook aggregates assignment, quiz and manual grades per course.
package gradebook

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// Sentinel errors.
var (
	ErrForbidden       = errors.New("gradebook: forbidden")
	ErrItemNotFound    = errors.New("gradebook: grade item not found")
	ErrStudentNotFound = errors.New("gradebook: student not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string { return "gradebook: validation failed" }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "gradebook",
		Version:      "0.1.0",
		Description:  "Course gradebook aggregating assignment, quiz and manual grades",
		Dependencies: []string{"courses", "identity", "assignments", "quizzes", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	sql, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("gradebook: read migration: %v", err))
	}
	return []database.Migration{{
		Module:  "gradebook",
		Version: 1,
		Name:    "init",
		SQL:     string(sql),
	}}
}

// StudentRef is a course student.
type StudentRef struct {
	UserID      string
	Email       string
	DisplayName string
}

// Roster provides enrolled students for a course.
type Roster interface {
	ListStudents(ctx context.Context, p auth.Principal, courseID string) ([]StudentRef, error)
}

// SourceItem is an automatic gradebook item provided by a module.
type SourceItem struct {
	Key      string
	Type     string
	Title    string
	MaxScore int
	Grades   map[string]int
}

// AssignmentSource provides assignment grades for a course.
type AssignmentSource interface {
	CourseItems(ctx context.Context, courseID string) ([]SourceItem, error)
}

// QuizSource provides quiz grades for a course.
type QuizSource interface {
	CourseItems(ctx context.Context, courseID string) ([]SourceItem, error)
}

// Item is a gradebook column.
type Item struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	MaxScore int    `json:"max_score"`
	Editable bool   `json:"editable"`
	ManualID string `json:"manual_id,omitempty"`
}

// Row is a student's grade line.
type Row struct {
	UserID      string            `json:"user_id"`
	Email       string            `json:"email"`
	DisplayName string            `json:"display_name"`
	Scores      map[string]int    `json:"scores"`
	Feedbacks   map[string]string `json:"feedbacks,omitempty"`
	TotalEarned int               `json:"total_earned"`
	TotalMax    int               `json:"total_max"`
}

// Gradebook is the gradebook view of a course.
type Gradebook struct {
	CourseID  string `json:"course_id"`
	CanManage bool   `json:"can_manage"`
	Items     []Item `json:"items"`
	Rows      []Row  `json:"rows"`
}

// ManualGrade is a manually entered grade.
type ManualGrade struct {
	ItemID    string `json:"item_id"`
	UserID    string `json:"user_id"`
	Grade     int    `json:"grade"`
	Feedback  string `json:"feedback"`
	UpdatedAt string `json:"updated_at"`
	UpdatedBy string `json:"updated_by"`
}

// CreateItemInput is the payload for creating a manual grade item.
type CreateItemInput struct {
	Title    string `json:"title"`
	MaxScore int    `json:"max_score"`
}

// UpdateItemInput is the payload for updating a manual grade item.
type UpdateItemInput struct {
	Title    *string `json:"title"`
	MaxScore *int    `json:"max_score"`
}

// SetGradeInput is the payload for setting a manual grade.
type SetGradeInput struct {
	Grade    int    `json:"grade"`
	Feedback string `json:"feedback"`
}

type manualItem struct {
	ID        string
	CourseID  string
	Title     string
	MaxScore  int
	CreatedBy string
	CreatedAt string
	UpdatedAt string
}

type itemWithGrades struct {
	Item
	grades   map[string]int
	feedback map[string]string
}

// Service implements gradebook operations.
type Service struct {
	db          *database.DB
	repo        *repository
	courses     courseaccess.Checker
	roster      Roster
	assignments AssignmentSource
	quizzes     QuizSource
	audit       audit.Recorder
	now         func() time.Time
}

// NewService returns a gradebook service.
func NewService(db *database.DB, courses courseaccess.Checker, roster Roster, assignments AssignmentSource, quizzes QuizSource, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{
		db:          db,
		repo:        newRepository(db),
		courses:     courses,
		roster:      roster,
		assignments: assignments,
		quizzes:     quizzes,
		audit:       recorder,
		now:         time.Now,
	}
}

// Get returns the gradebook of a course. Managers get all students; students
// get only their own row.
func (s *Service) Get(ctx context.Context, p auth.Principal, courseID string) (Gradebook, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Gradebook{}, err
	}
	items, err := s.buildItems(ctx, courseID)
	if err != nil {
		return Gradebook{}, err
	}
	out := Gradebook{
		CourseID:  courseID,
		CanManage: ref.CanManage,
		Items:     make([]Item, 0, len(items)),
		Rows:      make([]Row, 0),
	}
	for _, it := range items {
		out.Items = append(out.Items, it.Item)
	}
	if ref.CanManage {
		students, err := s.roster.ListStudents(ctx, p, courseID)
		if err != nil {
			return Gradebook{}, err
		}
		out.Rows = make([]Row, 0, len(students))
		for _, stu := range students {
			out.Rows = append(out.Rows, buildRow(stu.UserID, stu.Email, stu.DisplayName, items))
		}
	} else {
		out.Rows = append(out.Rows, buildRow(p.UserID, p.Email, p.DisplayName, items))
	}
	return out, nil
}

// CreateItem creates a manual grade item.
func (s *Service) CreateItem(ctx context.Context, p auth.Principal, courseID string, in CreateItemInput) (Item, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Item{}, err
	}
	if !ref.CanManage {
		return Item{}, ErrForbidden
	}
	title := strings.TrimSpace(in.Title)
	fields := validateItem(title, in.MaxScore)
	if len(fields) > 0 {
		return Item{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	item := manualItem{
		ID: idgen.New(), CourseID: courseID, Title: title, MaxScore: in.MaxScore,
		CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.InsertItem(ctx, item); err != nil {
		return Item{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "gradebook.item.created",
		TargetType: "grade_item", TargetID: item.ID,
		Metadata: map[string]any{"course_id": courseID, "title": item.Title},
	})
	return manualItemView(item), nil
}

// UpdateItem updates a manual grade item.
func (s *Service) UpdateItem(ctx context.Context, p auth.Principal, itemID string, in UpdateItemInput) (Item, error) {
	item, err := s.repo.GetItem(ctx, itemID)
	if err != nil {
		return Item{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, item.CourseID)
	if err != nil {
		return Item{}, err
	}
	if !ref.CanManage {
		return Item{}, ErrForbidden
	}
	title := item.Title
	maxScore := item.MaxScore
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.MaxScore != nil {
		maxScore = *in.MaxScore
	}
	fields := validateItem(title, maxScore)
	if len(fields) > 0 {
		return Item{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.repo.UpdateItem(ctx, itemID, title, maxScore, now); err != nil {
		return Item{}, err
	}
	item.Title = title
	item.MaxScore = maxScore
	item.UpdatedAt = now
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "gradebook.item.updated",
		TargetType: "grade_item", TargetID: item.ID,
		Metadata: map[string]any{"course_id": item.CourseID, "title": item.Title},
	})
	return manualItemView(item), nil
}

// DeleteItem deletes a manual grade item and its grades.
func (s *Service) DeleteItem(ctx context.Context, p auth.Principal, itemID string) error {
	item, err := s.repo.GetItem(ctx, itemID)
	if err != nil {
		return err
	}
	ref, err := s.courses.CheckAccess(ctx, p, item.CourseID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if err := s.repo.DeleteItem(ctx, itemID); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "gradebook.item.deleted",
		TargetType: "grade_item", TargetID: item.ID,
		Metadata: map[string]any{"course_id": item.CourseID, "title": item.Title},
	})
	return nil
}

// SetGrade records a manual grade for a student.
func (s *Service) SetGrade(ctx context.Context, p auth.Principal, itemID, userID string, in SetGradeInput) (ManualGrade, error) {
	item, err := s.repo.GetItem(ctx, itemID)
	if err != nil {
		return ManualGrade{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, item.CourseID)
	if err != nil {
		return ManualGrade{}, err
	}
	if !ref.CanManage {
		return ManualGrade{}, ErrForbidden
	}
	feedback := strings.TrimSpace(in.Feedback)
	fields := map[string]string{}
	if in.Grade < 0 || in.Grade > item.MaxScore {
		fields["grade"] = fmt.Sprintf("must be between 0 and %d", item.MaxScore)
	}
	if utf8.RuneCountInString(feedback) > 5000 {
		fields["feedback"] = "must be at most 5000 characters"
	}
	if len(fields) > 0 {
		return ManualGrade{}, &ValidationError{Fields: fields}
	}
	students, err := s.roster.ListStudents(ctx, p, item.CourseID)
	if err != nil {
		return ManualGrade{}, err
	}
	found := false
	for _, stu := range students {
		if stu.UserID == userID {
			found = true
			break
		}
	}
	if !found {
		return ManualGrade{}, ErrStudentNotFound
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	grade := ManualGrade{
		ItemID: itemID, UserID: userID, Grade: in.Grade, Feedback: feedback,
		UpdatedAt: now, UpdatedBy: p.UserID,
	}
	if err := s.repo.UpsertGrade(ctx, grade); err != nil {
		return ManualGrade{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "gradebook.grade.updated",
		TargetType: "grade_item", TargetID: itemID,
		Metadata: map[string]any{"course_id": item.CourseID, "user_id": userID, "grade": in.Grade},
	})
	return grade, nil
}

func (s *Service) buildItems(ctx context.Context, courseID string) ([]itemWithGrades, error) {
	manualItems, err := s.repo.ListItems(ctx, courseID)
	if err != nil {
		return nil, err
	}
	manualGrades, err := s.repo.ListGradesByCourse(ctx, courseID)
	if err != nil {
		return nil, err
	}
	out := make([]itemWithGrades, 0, len(manualItems))
	for _, item := range manualItems {
		grades := map[string]int{}
		feedback := map[string]string{}
		if byUser, ok := manualGrades[item.ID]; ok {
			for userID, g := range byUser {
				grades[userID] = g.Grade
				if g.Feedback != "" {
					feedback[userID] = g.Feedback
				}
			}
		}
		out = append(out, itemWithGrades{
			Item: manualItemView(item), grades: grades, feedback: feedback,
		})
	}
	if s.assignments != nil {
		items, err := s.assignments.CourseItems(ctx, courseID)
		if err != nil {
			return nil, err
		}
		for _, src := range items {
			out = append(out, itemWithGrades{Item: Item{
				Key: src.Key, Type: src.Type, Title: src.Title, MaxScore: src.MaxScore,
			}, grades: nonNilMap(src.Grades)})
		}
	}
	if s.quizzes != nil {
		items, err := s.quizzes.CourseItems(ctx, courseID)
		if err != nil {
			return nil, err
		}
		for _, src := range items {
			out = append(out, itemWithGrades{Item: Item{
				Key: src.Key, Type: src.Type, Title: src.Title, MaxScore: src.MaxScore,
			}, grades: nonNilMap(src.Grades)})
		}
	}
	return out, nil
}

func buildRow(userID, email, displayName string, items []itemWithGrades) Row {
	row := Row{
		UserID: userID, Email: email, DisplayName: displayName,
		Scores: map[string]int{}, Feedbacks: map[string]string{},
	}
	for _, it := range items {
		if grade, ok := it.grades[userID]; ok {
			row.Scores[it.Key] = grade
			row.TotalEarned += grade
			row.TotalMax += it.MaxScore
		}
		if fb, ok := it.feedback[userID]; ok {
			row.Feedbacks[it.Key] = fb
		}
	}
	if len(row.Feedbacks) == 0 {
		row.Feedbacks = nil
	}
	return row
}

func nonNilMap(in map[string]int) map[string]int {
	if in == nil {
		return map[string]int{}
	}
	return in
}

func manualItemView(item manualItem) Item {
	return Item{
		Key: "manual:" + item.ID, Type: "manual", Title: item.Title,
		MaxScore: item.MaxScore, Editable: true, ManualID: item.ID,
	}
}

func validateItem(title string, maxScore int) map[string]string {
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if maxScore < 1 || maxScore > 1000 {
		fields["max_score"] = "must be between 1 and 1000"
	}
	return fields
}
