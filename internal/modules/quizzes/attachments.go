package quizzes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/idgen"
)

const maxAttachmentBytes = 5 << 20

var allowedAttachmentMimes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
}

// SetFileStore configures storage for question image attachments.
func (s *Service) SetFileStore(store FileStore) {
	if store != nil {
		s.files = store
	}
}

func (s *Service) attachQuestionAttachment(ctx context.Context, q *Question) {
	attachment, err := s.repo.GetAttachment(ctx, q.ID)
	if err == nil {
		q.Attachment = &attachment
	}
}

func (s *Service) attachQuizQuestionAttachment(ctx context.Context, q *QuizQuestion) {
	attachment, err := s.repo.GetAttachment(ctx, q.ID)
	if err == nil {
		q.Attachment = &attachment
	}
}

// UploadQuestionAttachment replaces the image attached to a question.
func (s *Service) UploadQuestionAttachment(ctx context.Context, p auth.Principal, questionID, rawName string, data []byte) (Attachment, error) {
	q, ref, err := s.questionAccess(ctx, p, questionID)
	if err != nil {
		return Attachment{}, err
	}
	if !ref.CanManage {
		return Attachment{}, ErrForbidden
	}
	if s.files == nil {
		return Attachment{}, fmt.Errorf("quizzes: file storage is not configured")
	}
	fields := map[string]string{}
	if len(data) == 0 {
		fields["file"] = "is required"
	} else if len(data) > maxAttachmentBytes {
		fields["file"] = "must be at most 5 MiB"
	} else if mime := http.DetectContentType(data); !allowedAttachmentMimes[mime] {
		fields["file"] = "must be a JPEG, PNG, GIF or WebP image"
	}
	if len(fields) > 0 {
		return Attachment{}, &ValidationError{Fields: fields}
	}
	name := sanitizeAttachmentName(rawName)
	attachment := Attachment{
		ID: idgen.New(), FileName: name, MimeType: http.DetectContentType(data),
		FileSize: len(data), CreatedAt: s.now().UTC().Format(time.RFC3339Nano),
	}
	old, oldErr := s.repo.GetAttachment(ctx, questionID)
	if err := s.files.Save(ctx, attachment.ID, data); err != nil {
		return Attachment{}, fmt.Errorf("quizzes: save attachment: %w", err)
	}
	if err := s.repo.UpsertAttachment(ctx, questionID, attachment); err != nil {
		_ = s.files.Delete(ctx, attachment.ID)
		return Attachment{}, err
	}
	if oldErr == nil && old.ID != "" {
		_ = s.files.Delete(ctx, old.ID)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "question.attachment.uploaded",
		TargetType: "question", TargetID: q.ID,
		Metadata: map[string]any{"course_id": q.CourseID, "file_name": attachment.FileName, "size": attachment.FileSize},
	})
	return attachment, nil
}

// GetQuestionAttachment opens the image attached to a question for a course reader.
func (s *Service) GetQuestionAttachment(ctx context.Context, p auth.Principal, questionID string) (Attachment, io.ReadCloser, error) {
	if s.files == nil {
		return Attachment{}, nil, fmt.Errorf("quizzes: file storage is not configured")
	}
	q, err := s.repo.GetQuestion(ctx, questionID)
	if err != nil {
		return Attachment{}, nil, err
	}
	ref, err := s.courses.CheckAccess(ctx, p, q.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrForbidden) {
			return Attachment{}, nil, ErrForbidden
		}
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Attachment{}, nil, ErrQuestionNotFound
		}
		return Attachment{}, nil, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return Attachment{}, nil, ErrForbidden
	}
	attachment, err := s.repo.GetAttachment(ctx, questionID)
	if err != nil {
		return Attachment{}, nil, err
	}
	reader, err := s.files.Open(ctx, attachment.ID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Attachment{}, nil, ErrAttachmentNotFound
		}
		return Attachment{}, nil, fmt.Errorf("quizzes: open attachment: %w", err)
	}
	return attachment, reader, nil
}

// DeleteQuestionAttachment removes the image attached to a question.
func (s *Service) DeleteQuestionAttachment(ctx context.Context, p auth.Principal, questionID string) error {
	q, ref, err := s.questionAccess(ctx, p, questionID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	attachment, err := s.repo.GetAttachment(ctx, questionID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteAttachment(ctx, questionID); err != nil {
		return err
	}
	if s.files != nil {
		_ = s.files.Delete(ctx, attachment.ID)
	}
	_ = s.audit.Record(ctx, audit.Event{
		OrgID: p.OrgID, ActorID: p.UserID, Action: "question.attachment.deleted",
		TargetType: "question", TargetID: q.ID,
		Metadata: map[string]any{"course_id": q.CourseID, "file_name": attachment.FileName},
	})
	return nil
}

// BackupFileKeys returns storage keys of all question attachments.
func (s *Service) BackupFileKeys(ctx context.Context) ([]string, error) {
	return s.repo.ListAllAttachmentIDs(ctx)
}

// CleanupCourseFiles removes stored attachment files for a deleted course.
func (s *Service) CleanupCourseFiles(ctx context.Context, courseID string) error {
	if s.files == nil {
		return nil
	}
	ids, err := s.repo.ListAttachmentIDsByCourse(ctx, courseID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		_ = s.files.Delete(ctx, id)
	}
	return nil
}

func sanitizeAttachmentName(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	if base == "." || base == string(filepath.Separator) || strings.TrimSpace(base) == "" {
		base = "image"
	}
	runes := []rune(base)
	if len(runes) > 200 {
		base = string(runes[:200])
	}
	if utf8.RuneCountInString(base) == 0 {
		return "image"
	}
	return base
}
