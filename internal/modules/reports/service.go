// Package reports builds course-level learning reports and CSV exports.
package reports

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// ErrForbidden is returned when a non-manager requests a course report.
var ErrForbidden = errors.New("reports: forbidden")

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "reports",
		Version:      "0.1.0",
		Description:  "Course reporting and CSV exports",
		Dependencies: []string{"courses", "identity", "audit"},
	}
}

// Migrations returns no database migrations for this module.
func Migrations() []database.Migration { return nil }

// ItemColumn describes a gradebook item column.
type ItemColumn struct {
	Key      string
	Title    string
	MaxScore int
}

// StudentData is the raw per-student grade data supplied by the application.
type StudentData struct {
	UserID      string
	Email       string
	DisplayName string
	Scores      map[string]int
	Percentage  *float64
}

// AssignmentData is raw assignment report data.
type AssignmentData struct {
	ID            string
	Title         string
	DueAt         string
	MaxScore      int
	Submitted     int
	Graded        int
	EnrolledCount int
}

// QuizData is raw quiz report data.
type QuizData struct {
	ID           string
	Title        string
	DueAt        string
	MaxScore     int
	Attempts     int
	AverageScore float64
	Passed       int
}

// CourseData is the raw data used to build a report.
type CourseData struct {
	CourseTitle string
	Items       []ItemColumn
	Students    []StudentData
	Assignments []AssignmentData
	Quizzes     []QuizData
}

// Source provides cross-module data for reports.
type Source interface {
	CourseData(ctx context.Context, p auth.Principal, courseID string) (CourseData, error)
}

// Item is a report gradebook column.
type Item struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	MaxScore int    `json:"max_score"`
}

// StudentRow is one student's grade summary.
type StudentRow struct {
	UserID      string         `json:"user_id"`
	Email       string         `json:"email"`
	DisplayName string         `json:"display_name"`
	Scores      map[string]int `json:"scores"`
	TotalEarned int            `json:"total_earned"`
	TotalMax    int            `json:"total_max"`
	Percentage  float64        `json:"percentage"`
}

// AssignmentRow is an assignment activity summary.
type AssignmentRow struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	DueAt          string  `json:"due_at"`
	MaxScore       int     `json:"max_score"`
	Submitted      int     `json:"submitted"`
	Graded         int     `json:"graded"`
	SubmissionRate float64 `json:"submission_rate"`
}

// QuizRow is a quiz activity summary.
type QuizRow struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	DueAt        string  `json:"due_at"`
	MaxScore     int     `json:"max_score"`
	Attempts     int     `json:"attempts"`
	AverageScore float64 `json:"average_score"`
	Passed       int     `json:"passed"`
}

// Summary aggregates course report metrics.
type Summary struct {
	StudentCount      int     `json:"student_count"`
	AssignmentCount   int     `json:"assignment_count"`
	QuizCount         int     `json:"quiz_count"`
	AveragePercentage float64 `json:"average_percentage"`
}

// Report is a course learning report.
type Report struct {
	GeneratedAt string          `json:"generated_at"`
	CourseID    string          `json:"course_id"`
	CourseTitle string          `json:"course_title"`
	Summary     Summary         `json:"summary"`
	Items       []Item          `json:"items"`
	Students    []StudentRow    `json:"students"`
	Assignments []AssignmentRow `json:"assignments"`
	Quizzes     []QuizRow       `json:"quizzes"`
}

// Service builds course reports.
type Service struct {
	courses courseaccess.Checker
	source  Source
	audit   audit.Recorder
	now     func() time.Time
}

// NewService returns a reports service.
func NewService(courses courseaccess.Checker, source Source, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{courses: courses, source: source, audit: recorder, now: time.Now}
}

// CourseReport builds the report for a course (course manager only).
func (s *Service) CourseReport(ctx context.Context, p auth.Principal, courseID string) (Report, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Report{}, err
		}
		return Report{}, err
	}
	if !ref.CanManage {
		return Report{}, ErrForbidden
	}
	data, err := s.source.CourseData(ctx, p, courseID)
	if err != nil {
		return Report{}, err
	}
	report := Report{
		GeneratedAt: s.now().UTC().Format(time.RFC3339),
		CourseID:    courseID,
		CourseTitle: data.CourseTitle,
		Items:       make([]Item, 0, len(data.Items)),
		Students:    make([]StudentRow, 0, len(data.Students)),
		Assignments: make([]AssignmentRow, 0, len(data.Assignments)),
		Quizzes:     make([]QuizRow, 0, len(data.Quizzes)),
	}
	maxByKey := make(map[string]int, len(data.Items))
	totalMax := 0
	for _, item := range data.Items {
		report.Items = append(report.Items, Item(item))
		maxByKey[item.Key] = item.MaxScore
		totalMax += item.MaxScore
	}
	studentCount := len(data.Students)
	var percentSum float64
	percentCount := 0
	for _, student := range data.Students {
		row := StudentRow{
			UserID: student.UserID, Email: student.Email, DisplayName: student.DisplayName,
			Scores: map[string]int{}, TotalMax: totalMax,
		}
		for key, score := range student.Scores {
			if _, ok := maxByKey[key]; !ok {
				continue
			}
			row.Scores[key] = score
			row.TotalEarned += score
		}
		if student.Percentage != nil {
			row.Percentage = round2(*student.Percentage)
			percentSum += row.Percentage
			percentCount++
		} else if totalMax > 0 {
			row.Percentage = round2(float64(row.TotalEarned) * 100 / float64(totalMax))
			percentSum += row.Percentage
			percentCount++
		}
		report.Students = append(report.Students, row)
	}
	for _, a := range data.Assignments {
		rate := 0.0
		if studentCount > 0 {
			rate = round2(float64(a.Submitted) * 100 / float64(studentCount))
		}
		report.Assignments = append(report.Assignments, AssignmentRow{
			ID: a.ID, Title: a.Title, DueAt: a.DueAt, MaxScore: a.MaxScore,
			Submitted: a.Submitted, Graded: a.Graded, SubmissionRate: rate,
		})
	}
	for _, q := range data.Quizzes {
		report.Quizzes = append(report.Quizzes, QuizRow{
			ID: q.ID, Title: q.Title, DueAt: q.DueAt, MaxScore: q.MaxScore,
			Attempts: q.Attempts, AverageScore: round2(q.AverageScore), Passed: q.Passed,
		})
	}
	avg := 0.0
	if percentCount > 0 {
		avg = round2(percentSum / float64(percentCount))
	}
	report.Summary = Summary{
		StudentCount: studentCount, AssignmentCount: len(report.Assignments),
		QuizCount: len(report.Quizzes), AveragePercentage: avg,
	}
	return report, nil
}

// CourseCSV builds a CSV export of the course report (course manager only).
func (s *Service) CourseCSV(ctx context.Context, p auth.Principal, courseID string) ([]byte, error) {
	report, err := s.CourseReport(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	header := []string{"user_id", "email", "display_name"}
	for _, item := range report.Items {
		header = append(header, item.Title)
	}
	header = append(header, "total_earned", "total_max", "percentage")
	if err := writer.Write(header); err != nil {
		return nil, err
	}
	for _, student := range report.Students {
		record := []string{student.UserID, student.Email, student.DisplayName}
		for _, item := range report.Items {
			if score, ok := student.Scores[item.Key]; ok {
				record = append(record, strconv.Itoa(score))
			} else {
				record = append(record, "")
			}
		}
		record = append(record,
			strconv.Itoa(student.TotalEarned),
			strconv.Itoa(student.TotalMax),
			strconv.FormatFloat(student.Percentage, 'f', 2, 64),
		)
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "report.exported",
		TargetType: "course", TargetID: courseID,
		Metadata: map[string]any{"students": len(report.Students), "format": "csv"},
	})
	return buf.Bytes(), nil
}

func round2(value float64) float64 {
	return math.Round(value*100) / 100
}
