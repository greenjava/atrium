// Package forums manages course discussion forums.
package forums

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
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/groupaccess"
	"github.com/jwaechter/atrium/internal/platform/idgen"
	"github.com/jwaechter/atrium/internal/platform/module"
	"github.com/jwaechter/atrium/internal/platform/notify"
)

// Sentinel errors.
var (
	ErrForbidden          = errors.New("forums: forbidden")
	ErrForumNotFound      = errors.New("forums: forum not found")
	ErrDiscussionNotFound = errors.New("forums: discussion not found")
	ErrPostNotFound       = errors.New("forums: post not found")
)

// ValidationError carries per-field validation messages.
type ValidationError struct{ Fields map[string]string }

func (e *ValidationError) Error() string { return "forums: validation failed" }

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:           "forums",
		Version:      "0.1.0",
		Description:  "Course discussion forums",
		Dependencies: []string{"courses", "identity", "audit"},
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	sql, err := migrationsFS.ReadFile("migrations/0001_init.sql")
	if err != nil {
		panic(fmt.Sprintf("forums: read migration: %v", err))
	}
	return []database.Migration{{Module: "forums", Version: 1, Name: "init", SQL: string(sql)}}
}

// Forum is a course discussion forum.
type Forum struct {
	ID              string `json:"id"`
	CourseID        string `json:"course_id"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	CreatedBy       string `json:"created_by"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	CanManage       bool   `json:"can_manage"`
	DiscussionCount int    `json:"discussion_count"`
}

// Discussion is a forum thread.
type Discussion struct {
	ID         string `json:"id"`
	ForumID    string `json:"forum_id"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	AuthorID   string `json:"author_id"`
	AuthorName string `json:"author_name"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
	PostCount  int    `json:"post_count"`
}

// Post is a reply in a discussion.
type Post struct {
	ID           string `json:"id"`
	DiscussionID string `json:"discussion_id"`
	AuthorID     string `json:"author_id"`
	AuthorName   string `json:"author_name"`
	Body         string `json:"body"`
	CreatedAt    string `json:"created_at"`
}

// ForumDetail is a forum with its discussions.
type ForumDetail struct {
	Forum
	Discussions []Discussion `json:"discussions"`
}

// DiscussionDetail is a discussion with its posts.
type DiscussionDetail struct {
	Discussion
	Posts []Post `json:"posts"`
}

// Input payloads.
type ForumInput struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

type UpdateForumInput struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
}

type DiscussionInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type PostInput struct {
	Body string `json:"body"`
}

// Service implements forum operations.
type Service struct {
	db          *database.DB
	courses     courseaccess.Checker
	users       directory.Users
	audit       audit.Recorder
	notifier    notify.Notifier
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

// NewService returns a forums service.
func NewService(db *database.DB, courses courseaccess.Checker, users directory.Users, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.NopRecorder{}
	}
	return &Service{db: db, courses: courses, users: users, audit: recorder, now: time.Now}
}

// ListForums lists course forums.
func (s *Service) ListForums(ctx context.Context, p auth.Principal, courseID string) ([]Forum, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT f.id, f.course_id, f.title, f.description, f.created_by, f.created_at, f.updated_at,
		        (SELECT COUNT(*) FROM forum_discussions d WHERE d.forum_id = f.id)
		 FROM forums f WHERE f.course_id = ? ORDER BY f.created_at, f.id`), courseID)
	if err != nil {
		return nil, fmt.Errorf("forums: list forums: %w", err)
	}
	out := make([]Forum, 0)
	for rows.Next() {
		var f Forum
		if err := rows.Scan(&f.ID, &f.CourseID, &f.Title, &f.Description, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt, &f.DiscussionCount); err != nil {
			_ = rows.Close()
			return nil, err
		}
		f.CanManage = ref.CanManage
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if !ref.CanManage && s.groupAccess != nil {
		filtered := make([]Forum, 0, len(out))
		for _, f := range out {
			allowed, err := s.groupAccess.CanAccessContent(ctx, p.UserID, courseID, "forum", f.ID)
			if err != nil {
				return nil, err
			}
			if allowed {
				filtered = append(filtered, f)
			}
		}
		out = filtered
	}
	return out, nil
}

// CreateForum creates a forum (manager only).
func (s *Service) CreateForum(ctx context.Context, p auth.Principal, courseID string, in ForumInput) (Forum, error) {
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return Forum{}, err
	}
	if !ref.CanManage {
		return Forum{}, ErrForbidden
	}
	title, desc, fields := validateForum(in.Title, in.Description)
	if len(fields) > 0 {
		return Forum{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	f := Forum{ID: idgen.New(), CourseID: courseID, Title: title, Description: desc, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now, CanManage: true}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO forums (id, course_id, title, description, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`),
		f.ID, f.CourseID, f.Title, f.Description, f.CreatedBy, f.CreatedAt, f.UpdatedAt); err != nil {
		return Forum{}, fmt.Errorf("forums: insert forum: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "forum.created", TargetType: "forum", TargetID: f.ID, Metadata: map[string]any{"course_id": courseID, "title": f.Title}})
	return f, nil
}

// UpdateForum updates a forum (manager only).
func (s *Service) UpdateForum(ctx context.Context, p auth.Principal, forumID string, in UpdateForumInput) (Forum, error) {
	f, ref, err := s.forumAccess(ctx, p, forumID)
	if err != nil {
		return Forum{}, err
	}
	if !ref.CanManage {
		return Forum{}, ErrForbidden
	}
	title, desc := f.Title, f.Description
	if in.Title != nil {
		title = *in.Title
	}
	if in.Description != nil {
		desc = *in.Description
	}
	title, desc, fields := validateForum(title, desc)
	if len(fields) > 0 {
		return Forum{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`UPDATE forums SET title = ?, description = ?, updated_at = ? WHERE id = ?`), title, desc, now, forumID); err != nil {
		return Forum{}, fmt.Errorf("forums: update forum: %w", err)
	}
	f.Title, f.Description, f.UpdatedAt, f.CanManage = title, desc, now, true
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "forum.updated", TargetType: "forum", TargetID: f.ID, Metadata: map[string]any{"course_id": f.CourseID, "title": f.Title}})
	return f, nil
}

// DeleteForum deletes a forum (manager only).
func (s *Service) DeleteForum(ctx context.Context, p auth.Principal, forumID string) error {
	f, ref, err := s.forumAccess(ctx, p, forumID)
	if err != nil {
		return err
	}
	if !ref.CanManage {
		return ErrForbidden
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM forums WHERE id = ?`), forumID); err != nil {
		return fmt.Errorf("forums: delete forum: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "forum.deleted", TargetType: "forum", TargetID: f.ID, Metadata: map[string]any{"course_id": f.CourseID, "title": f.Title}})
	return nil
}

// GetForum returns a forum with its discussions.
func (s *Service) GetForum(ctx context.Context, p auth.Principal, forumID string) (ForumDetail, error) {
	f, ref, err := s.forumAccess(ctx, p, forumID)
	if err != nil {
		return ForumDetail{}, err
	}
	f.CanManage = ref.CanManage
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT d.id, d.forum_id, d.title, d.body, d.author_id, d.created_at, d.updated_at,
		        (SELECT COUNT(*) FROM forum_posts p WHERE p.discussion_id = d.id)
		 FROM forum_discussions d WHERE d.forum_id = ? ORDER BY d.created_at DESC, d.id DESC`), forumID)
	if err != nil {
		return ForumDetail{}, fmt.Errorf("forums: list discussions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	discussions := make([]Discussion, 0)
	for rows.Next() {
		var d Discussion
		if err := rows.Scan(&d.ID, &d.ForumID, &d.Title, &d.Body, &d.AuthorID, &d.CreatedAt, &d.UpdatedAt, &d.PostCount); err != nil {
			return ForumDetail{}, err
		}
		discussions = append(discussions, d)
	}
	if err := rows.Err(); err != nil {
		return ForumDetail{}, err
	}
	discussions = s.enrichDiscussions(ctx, discussions)
	f.DiscussionCount = len(discussions)
	return ForumDetail{Forum: f, Discussions: discussions}, nil
}

// CreateDiscussion creates a discussion in a forum (any course reader).
func (s *Service) CreateDiscussion(ctx context.Context, p auth.Principal, forumID string, in DiscussionInput) (Discussion, error) {
	f, _, err := s.forumAccess(ctx, p, forumID)
	if err != nil {
		return Discussion{}, err
	}
	title := strings.TrimSpace(in.Title)
	body := strings.TrimSpace(in.Body)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if n := utf8.RuneCountInString(body); n < 1 || n > 20000 {
		fields["body"] = "must be between 1 and 20000 characters"
	}
	if len(fields) > 0 {
		return Discussion{}, &ValidationError{Fields: fields}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	d := Discussion{ID: idgen.New(), ForumID: forumID, Title: title, Body: body, AuthorID: p.UserID, AuthorName: p.DisplayName, CreatedAt: now, UpdatedAt: now}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO forum_discussions (id, forum_id, title, body, author_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`),
		d.ID, d.ForumID, d.Title, d.Body, d.AuthorID, d.CreatedAt, d.UpdatedAt); err != nil {
		return Discussion{}, fmt.Errorf("forums: insert discussion: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "forum.discussion.created", TargetType: "discussion", TargetID: d.ID, Metadata: map[string]any{"course_id": f.CourseID, "forum_id": forumID}})
	if s.notifier != nil {
		_ = s.notifier.NotifyCourse(ctx, notify.Notification{
			OrgID: p.OrgID, Type: "forum.discussion.created", Title: "New discussion: " + d.Title,
			Body: d.Body, Link: "/courses/" + f.CourseID + "/forums",
		}, f.CourseID, p.UserID)
	}
	return d, nil
}

// GetDiscussion returns a discussion with its posts.
func (s *Service) GetDiscussion(ctx context.Context, p auth.Principal, discussionID string) (DiscussionDetail, error) {
	d, f, _, err := s.discussionAccess(ctx, p, discussionID)
	if err != nil {
		return DiscussionDetail{}, err
	}
	_ = f
	d = s.enrichDiscussions(ctx, []Discussion{d})[0]
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, discussion_id, author_id, body, created_at FROM forum_posts WHERE discussion_id = ? ORDER BY created_at, id`), discussionID)
	if err != nil {
		return DiscussionDetail{}, fmt.Errorf("forums: list posts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	posts := make([]Post, 0)
	for rows.Next() {
		var post Post
		if err := rows.Scan(&post.ID, &post.DiscussionID, &post.AuthorID, &post.Body, &post.CreatedAt); err != nil {
			return DiscussionDetail{}, err
		}
		posts = append(posts, post)
	}
	if err := rows.Err(); err != nil {
		return DiscussionDetail{}, err
	}
	posts = s.enrichPosts(ctx, posts)
	d.PostCount = len(posts)
	return DiscussionDetail{Discussion: d, Posts: posts}, nil
}

// DeleteDiscussion deletes a discussion (author or manager).
func (s *Service) DeleteDiscussion(ctx context.Context, p auth.Principal, discussionID string) error {
	d, f, ref, err := s.discussionAccess(ctx, p, discussionID)
	if err != nil {
		return err
	}
	if !ref.CanManage && d.AuthorID != p.UserID {
		return ErrForbidden
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM forum_discussions WHERE id = ?`), discussionID); err != nil {
		return fmt.Errorf("forums: delete discussion: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "forum.discussion.deleted", TargetType: "discussion", TargetID: discussionID, Metadata: map[string]any{"course_id": f.CourseID}})
	return nil
}

// CreatePost adds a reply to a discussion (any course reader).
func (s *Service) CreatePost(ctx context.Context, p auth.Principal, discussionID string, in PostInput) (Post, error) {
	d, f, _, err := s.discussionAccess(ctx, p, discussionID)
	if err != nil {
		return Post{}, err
	}
	body := strings.TrimSpace(in.Body)
	if n := utf8.RuneCountInString(body); n < 1 || n > 20000 {
		return Post{}, &ValidationError{Fields: map[string]string{"body": "must be between 1 and 20000 characters"}}
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	post := Post{ID: idgen.New(), DiscussionID: discussionID, AuthorID: p.UserID, AuthorName: p.DisplayName, Body: body, CreatedAt: now}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(
		`INSERT INTO forum_posts (id, discussion_id, author_id, body, created_at) VALUES (?, ?, ?, ?, ?)`),
		post.ID, post.DiscussionID, post.AuthorID, post.Body, post.CreatedAt); err != nil {
		return Post{}, fmt.Errorf("forums: insert post: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`UPDATE forum_discussions SET updated_at = ? WHERE id = ?`), now, discussionID); err != nil {
		return Post{}, fmt.Errorf("forums: touch discussion: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "forum.post.created", TargetType: "post", TargetID: post.ID, Metadata: map[string]any{"course_id": f.CourseID, "discussion_id": discussionID}})
	if s.notifier != nil && d.AuthorID != p.UserID {
		_ = s.notifier.Notify(ctx, notify.Notification{
			OrgID: p.OrgID, Type: "forum.post.created", Title: "New reply on: " + d.Title,
			Body: post.Body, Link: "/courses/" + f.CourseID + "/forums",
		}, d.AuthorID)
	}
	return post, nil
}

// DeletePost deletes a reply (author or manager).
func (s *Service) DeletePost(ctx context.Context, p auth.Principal, postID string) error {
	var post Post
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, discussion_id, author_id, body, created_at FROM forum_posts WHERE id = ?`), postID).
		Scan(&post.ID, &post.DiscussionID, &post.AuthorID, &post.Body, &post.CreatedAt)
	if database.IsNoRows(err) {
		return ErrPostNotFound
	}
	if err != nil {
		return fmt.Errorf("forums: get post: %w", err)
	}
	_, f, ref, err := s.discussionAccess(ctx, p, post.DiscussionID)
	if err != nil {
		return err
	}
	if !ref.CanManage && post.AuthorID != p.UserID {
		return ErrForbidden
	}
	if _, err := s.db.ExecContext(ctx, s.db.Rebind(`DELETE FROM forum_posts WHERE id = ?`), postID); err != nil {
		return fmt.Errorf("forums: delete post: %w", err)
	}
	_ = s.audit.Record(ctx, audit.Event{OrgID: p.OrgID, ActorID: p.UserID, Action: "forum.post.deleted", TargetType: "post", TargetID: postID, Metadata: map[string]any{"course_id": f.CourseID}})
	return nil
}

func (s *Service) forumAccess(ctx context.Context, p auth.Principal, forumID string) (Forum, courseaccess.CourseRef, error) {
	var f Forum
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, description, created_by, created_at, updated_at FROM forums WHERE id = ?`), forumID).
		Scan(&f.ID, &f.CourseID, &f.Title, &f.Description, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt)
	if database.IsNoRows(err) {
		return Forum{}, courseaccess.CourseRef{}, ErrForumNotFound
	}
	if err != nil {
		return Forum{}, courseaccess.CourseRef{}, fmt.Errorf("forums: get forum: %w", err)
	}
	ref, err := s.courses.CheckAccess(ctx, p, f.CourseID)
	if err != nil {
		if errors.Is(err, courseaccess.ErrNotFound) {
			return Forum{}, courseaccess.CourseRef{}, ErrForumNotFound
		}
		return Forum{}, courseaccess.CourseRef{}, err
	}
	if !ref.CanManage && s.groupAccess != nil {
		allowed, err := s.groupAccess.CanAccessContent(ctx, p.UserID, f.CourseID, "forum", f.ID)
		if err != nil {
			return Forum{}, courseaccess.CourseRef{}, err
		}
		if !allowed {
			return Forum{}, courseaccess.CourseRef{}, ErrForumNotFound
		}
	}
	return f, ref, nil
}

func (s *Service) discussionAccess(ctx context.Context, p auth.Principal, discussionID string) (Discussion, Forum, courseaccess.CourseRef, error) {
	var d Discussion
	err := s.db.QueryRowContext(ctx, s.db.Rebind(
		`SELECT id, forum_id, title, body, author_id, created_at, updated_at FROM forum_discussions WHERE id = ?`), discussionID).
		Scan(&d.ID, &d.ForumID, &d.Title, &d.Body, &d.AuthorID, &d.CreatedAt, &d.UpdatedAt)
	if database.IsNoRows(err) {
		return Discussion{}, Forum{}, courseaccess.CourseRef{}, ErrDiscussionNotFound
	}
	if err != nil {
		return Discussion{}, Forum{}, courseaccess.CourseRef{}, fmt.Errorf("forums: get discussion: %w", err)
	}
	f, ref, err := s.forumAccess(ctx, p, d.ForumID)
	if err != nil {
		return Discussion{}, Forum{}, courseaccess.CourseRef{}, err
	}
	return d, f, ref, nil
}

func (s *Service) enrichDiscussions(ctx context.Context, items []Discussion) []Discussion {
	ids := make([]string, 0, len(items))
	for _, d := range items {
		ids = append(ids, d.AuthorID)
	}
	users, err := s.users.ByIDs(ctx, ids)
	if err == nil {
		for i := range items {
			if u, ok := users[items[i].AuthorID]; ok {
				items[i].AuthorName = u.DisplayName
			}
		}
	}
	return items
}

func (s *Service) enrichPosts(ctx context.Context, items []Post) []Post {
	ids := make([]string, 0, len(items))
	for _, p := range items {
		ids = append(ids, p.AuthorID)
	}
	users, err := s.users.ByIDs(ctx, ids)
	if err == nil {
		for i := range items {
			if u, ok := users[items[i].AuthorID]; ok {
				items[i].AuthorName = u.DisplayName
			}
		}
	}
	return items
}

func validateForum(rawTitle, rawDesc string) (string, string, map[string]string) {
	title := strings.TrimSpace(rawTitle)
	desc := strings.TrimSpace(rawDesc)
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 200 {
		fields["title"] = "must be between 1 and 200 characters"
	}
	if utf8.RuneCountInString(desc) > 5000 {
		fields["description"] = "must be at most 5000 characters"
	}
	return title, desc, fields
}
