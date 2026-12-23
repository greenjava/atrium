// Package gradebook aggregates assignment, quiz and manual grades per course.
package gradebook

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"math"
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
	ErrForbidden        = errors.New("gradebook: forbidden")
	ErrItemNotFound     = errors.New("gradebook: grade item not found")
	ErrStudentNotFound  = errors.New("gradebook: student not found")
	ErrCategoryNotFound = errors.New("gradebook: category not found")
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
	first, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("gradebook: read migration 0001: %v", err))
	}
	second, err := migrationsFS.ReadFile("migrations/0002_categories.sql")
	if err != nil {
		panic(fmt.Sprintf("gradebook: read migration 0002: %v", err))
	}
	return []database.Migration{
		{Module: "gradebook", Version: 1, Name: "init", SQL: string(first)},
		{Module: "gradebook", Version: 2, Name: "categories", SQL: string(second)},
	}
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

// Category is a weighted gradebook category.
type Category struct {
	ID        string   `json:"id"`
	CourseID  string   `json:"course_id"`
	Title     string   `json:"title"`
	Weight    int      `json:"weight"`
	Position  int      `json:"position"`
	ItemKeys  []string `json:"item_keys"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

// CategoryInput is the payload for creating a category.
type CategoryInput struct {
	Title  string `json:"title"`
	Weight int    `json:"weight"`
}

// UpdateCategoryInput is the payload for updating a category.
type UpdateCategoryInput struct {
	Title  *string `json:"title"`
	Weight *int    `json:"weight"`
}

// SetCategoryItemsInput assigns gradebook items to a category.
type SetCategoryItemsInput struct {
	ItemKeys []string `json:"item_keys"`
}

// Row is a student's grade line.
type Row struct {
	UserID              string             `json:"user_id"`
	Email               string             `json:"email"`
	DisplayName         string             `json:"display_name"`
	Scores              map[string]int     `json:"scores"`
	Feedbacks           map[string]string  `json:"feedbacks,omitempty"`
	TotalEarned         int                `json:"total_earned"`
	TotalMax            int                `json:"total_max"`
	Percentage          float64            `json:"percentage"`
	CategoryPercentages map[string]float64 `json:"category_percentages,omitempty"`
}

// Gradebook is the gradebook view of a course.
type Gradebook struct {
	CourseID   string     `json:"course_id"`
	CanManage  bool       `json:"can_manage"`
	Weighted   bool       `json:"weighted"`
	Categories []Category `json:"categories"`
	Items      []Item     `json:"items"`
	Rows       []Row      `json:"rows"`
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
	categories, err := s.repo.ListCategories(ctx, courseID)
	if err != nil {
		return Gradebook{}, err
	}
	out := Gradebook{
		CourseID:   courseID,
		CanManage:  ref.CanManage,
		Weighted:   len(categories) > 0,
		Categories: categories,
		Items:      make([]Item, 0, len(items)),
		Rows:       make([]Row, 0),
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
			out.Rows = append(out.Rows, buildRow(stu.UserID, stu.Email, stu.DisplayName, items, categories))
		}
	} else {
		out.Rows = append(out.Rows, buildRow(p.UserID, p.Email, p.DisplayName, items, categories))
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

// CreateCategory creates a weighted gradebook category (course manager only).
func (s *Service) CreateCategory(ctx context.Context, p auth.Principal, courseID string, in CategoryInput) (Category, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Category{}, err
	}
	if !ref.CanManage {
		return Category{}, ErrForbidden
	}
	title := strings.TrimSpace(in.Title)
	fields := validateCategory(title, in.Weight)
	existing, err := s.repo.ListCategories(ctx, courseID)
	if err != nil {
		return Category{}, err
	}
	if len(fields) == 0 && categoryWeightTotal(existing, "")+in.Weight > 100 {
		fields["weight"] = "total category weights must not exceed 100"
	}
	if len(fields) > 0 {
		return Category{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	category := Category{
		ID: idgen.New(), CourseID: courseID, Title: title, Weight: in.Weight,
		Position: len(existing) + 1, CreatedAt: now, UpdatedAt: now, ItemKeys: []string{},
	}
	if err := s.repo.InsertCategory(ctx, category); err != nil {
		return Category{}, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "gradebook.category.created",
		TargetType: "grade_category", TargetID: category.ID,
		Metadata: map[string]any{"course_id": courseID, "title": category.Title, "weight": category.Weight},
	})
	return category, nil
}

// UpdateCategory updates a weighted gradebook category (course manager only).
func (s *Service) UpdateCategory(ctx context.Context, p auth.Principal, categoryID string, in UpdateCategoryInput) (Category, error) {
	category, err := s.repo.GetCategory(ctx, categoryID)
	if err != nil {
		return Category{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, category.CourseID)
	if err != nil {
		return Category{}, err
	}
	if !ref.CanManage {
		return Category{}, ErrForbidden
	}
	title := category.Title
	weight := category.Weight
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.Weight != nil {
		weight = *in.Weight
	}
	fields := validateCategory(title, weight)
	existing, err := s.repo.ListCategories(ctx, category.CourseID)
	if err != nil {
		return Category{}, err
	}
	if len(fields) == 0 && categoryWeightTotal(existing, category.ID)+weight > 100 {
		fields["weight"] = "total category weights must not exceed 100"
	}
	if len(fields) > 0 {
		return Category{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.repo.UpdateCategory(ctx, category.ID, title, weight, now); err != nil {
		return Category{}, err
	}
	category.Title = title
	category.Weight = weight
	category.UpdatedAt = now
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "gradebook.category.updated",
		TargetType: "grade_category", TargetID: category.ID,
		Metadata: map[string]any{"course_id": category.CourseID, "title": category.Title, "weight": category.Weight},
	})
	return category, nil
}

// DeleteCategory deletes a gradebook category and its item assignments.
func (s *Service) DeleteCategory(ctx context.Context, p auth.Principal, categoryID string) error {
	category, err := s.repo.GetCategory(ctx, categoryID)
	if err != nil {
		return err
	}
	ref, err := s.courses.CheckAccess(ctx, p, category.CourseID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if err := s.repo.DeleteCategory(ctx, categoryID); err != nil {
		return err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "gradebook.category.deleted",
		TargetType: "grade_category", TargetID: categoryID,
		Metadata: map[string]any{"course_id": category.CourseID, "title": category.Title},
	})
	return nil
}

// SetCategoryItems replaces the gradebook items assigned to a category.
func (s *Service) SetCategoryItems(ctx context.Context, p auth.Principal, categoryID string, in SetCategoryItemsInput) (Category, error) {
	category, err := s.repo.GetCategory(ctx, categoryID)
	if err != nil {
		return Category{}, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, category.CourseID)
	if err != nil {
		return Category{}, err
	}
	if !ref.CanManage {
		return Category{}, ErrForbidden
	}
	items, err := s.buildItems(ctx, category.CourseID)
	if err != nil {
		return Category{}, err
	}
	validKeys := make(map[string]bool, len(items))
	for _, it := range items {
		validKeys[it.Key] = true
	}
	seen := map[string]bool{}
	keys := make([]string, 0, len(in.ItemKeys))
	for _, raw := range in.ItemKeys {
		key := strings.TrimSpace(raw)
		if key == "" || seen[key] {
			continue
		}
		if !validKeys[key] {
			return Category{}, &ValidationError{Fields: map[string]string{"item_keys": "contains an unknown grade item"}}
		}
		seen[key] = true
		keys = append(keys, key)
	}
	if err := s.repo.SetCategoryItems(ctx, category, keys); err != nil {
		return Category{}, err
	}
	category.ItemKeys = keys
	category.UpdatedAt = s.now().UTC().Format(time.RFC3339Nano)
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "gradebook.category.items.updated",
		TargetType: "grade_category", TargetID: category.ID,
		Metadata: map[string]any{"course_id": category.CourseID, "item_count": len(keys)},
	})
	return category, nil
}

func validateCategory(title string, weight int) map[string]string {
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if weight < 1 || weight > 100 {
		fields["weight"] = "must be between 1 and 100"
	}
	return fields
}

func categoryWeightTotal(categories []Category, excludeID string) int {
	total := 0
	for _, c := range categories {
		if c.ID != excludeID {
			total += c.Weight
		}
	}
	return total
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

func buildRow(userID, email, displayName string, items []itemWithGrades, categories []Category) Row {
	row := Row{
		UserID: userID, Email: email, DisplayName: displayName,
		Scores: map[string]int{}, Feedbacks: map[string]string{},
	}
	maxByKey := make(map[string]int, len(items))
	for _, it := range items {
		maxByKey[it.Key] = it.MaxScore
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
	if len(categories) == 0 {
		if row.TotalMax > 0 {
			row.Percentage = roundPercentage(float64(row.TotalEarned) * 100 / float64(row.TotalMax))
		}
		return row
	}
	row.CategoryPercentages = map[string]float64{}
	weightedSum := 0.0
	weightTotal := 0
	for _, category := range categories {
		earned, max := 0, 0
		for _, key := range category.ItemKeys {
			if score, ok := row.Scores[key]; ok {
				earned += score
				max += maxByKey[key]
			}
		}
		if max <= 0 {
			continue
		}
		pct := roundPercentage(float64(earned) * 100 / float64(max))
		row.CategoryPercentages[category.ID] = pct
		weightedSum += float64(category.Weight) * pct
		weightTotal += category.Weight
	}
	if weightTotal > 0 {
		row.Percentage = roundPercentage(weightedSum / float64(weightTotal))
	}
	if len(row.CategoryPercentages) == 0 {
		row.CategoryPercentages = nil
	}
	return row
}

func roundPercentage(value float64) float64 {
	return math.Round(value*100) / 100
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
