package courses

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/filestore"
	"github.com/jwaechter/atrium/internal/platform/testutil"
)

type fakeUsers struct {
	byEmail map[string]directory.UserRef
}

func (f fakeUsers) FindByEmail(_ context.Context, email string) (directory.UserRef, error) {
	ref, ok := f.byEmail[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return directory.UserRef{}, directory.ErrUserNotFound
	}
	return ref, nil
}

func (f fakeUsers) ByIDs(_ context.Context, ids []string) (map[string]directory.UserRef, error) {
	out := map[string]directory.UserRef{}
	for _, id := range ids {
		for _, ref := range f.byEmail {
			if ref.ID == id {
				out[id] = ref
			}
		}
	}
	return out, nil
}

type fakeOrgs struct {
	members map[string]map[string]bool
}

func (f fakeOrgs) IsMember(_ context.Context, orgID, userID string) (bool, error) {
	return f.members[orgID][userID], nil
}

type captureAudit struct {
	events []audit.Event
}

func (c *captureAudit) Record(_ context.Context, event audit.Event) error {
	c.events = append(c.events, event)
	return nil
}

type courseEnv struct {
	svc      *Service
	recorder *captureAudit
	users    fakeUsers
	orgs     fakeOrgs
	store    *filestore.Store
	owner    auth.Principal
	teacher  auth.Principal
	student  auth.Principal
	student2 auth.Principal
	outsider auth.Principal
}

func newCourseEnv(t *testing.T) *courseEnv {
	t.Helper()
	db := testutil.DB(t, Migrations()...)
	users := fakeUsers{byEmail: map[string]directory.UserRef{
		"owner@example.com":    {ID: "owner", Email: "owner@example.com", DisplayName: "Owner"},
		"teacher@example.com":  {ID: "teacher", Email: "teacher@example.com", DisplayName: "Teacher"},
		"student@example.com":  {ID: "student", Email: "student@example.com", DisplayName: "Student"},
		"student2@example.com": {ID: "student2", Email: "student2@example.com", DisplayName: "Student Two"},
		"outsider@example.com": {ID: "outsider", Email: "outsider@example.com", DisplayName: "Outsider"},
	}}
	orgs := fakeOrgs{members: map[string]map[string]bool{
		"org1": {
			"owner": true, "teacher": true, "student": true, "student2": true,
		},
		"org2": {"owner": true},
	}}
	recorder := &captureAudit{}
	store, err := filestore.New(filepath.Join(t.TempDir(), "files"))
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, users, orgs, recorder, store, ImageOptions{})
	return &courseEnv{
		svc:      svc,
		recorder: recorder,
		users:    users,
		orgs:     orgs,
		store:    store,
		owner:    testutil.Principal("owner", "org1", authz.RoleOwner),
		teacher:  testutil.Principal("teacher", "org1", authz.RoleTeacher),
		student:  testutil.Principal("student", "org1", authz.RoleStudent),
		student2: testutil.Principal("student2", "org1", authz.RoleStudent),
		outsider: testutil.Principal("outsider", "org1", authz.RoleStudent),
	}
}

func TestCreateCourseAuthorizationAndDefaults(t *testing.T) {
	env := newCourseEnv(t)
	ctx := context.Background()

	if _, err := env.svc.Create(ctx, env.student, CreateCourseInput{Title: "Forbidden"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for student, got %v", err)
	}
	if len(env.recorder.events) != 0 {
		t.Fatalf("forbidden action must not be audited: %+v", env.recorder.events)
	}

	_, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: " ", Summary: strings.Repeat("x", 2001)})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	if validation.Fields["title"] == "" || validation.Fields["summary"] == "" {
		t.Fatalf("missing validation fields: %+v", validation.Fields)
	}

	detail, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "  Math  ", Summary: "  Algebra  "})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if detail.Title != "Math" || detail.Summary != "Algebra" {
		t.Fatalf("fields not trimmed: %+v", detail)
	}
	if detail.OrgID != "org1" || detail.CreatedBy != "teacher" || detail.ID == "" {
		t.Fatalf("unexpected course: %+v", detail)
	}
	if !detail.CanManage || detail.Enrolled {
		t.Fatalf("unexpected flags: %+v", detail)
	}
	if len(detail.Sections) != 1 || detail.Sections[0].Title != "Introduction" || detail.Sections[0].Position != 1 {
		t.Fatalf("default section missing: %+v", detail.Sections)
	}
	if detail.Resources == nil || len(detail.Resources) != 0 || detail.Enrolments == nil || len(detail.Enrolments) != 0 {
		t.Fatalf("expected non-nil empty collections: %+v", detail)
	}
	if len(env.recorder.events) != 1 || env.recorder.events[0].Action != "course.created" {
		t.Fatalf("audit events: %+v", env.recorder.events)
	}

	// A student cannot read a course they are not enrolled in.
	if _, err := env.svc.Get(ctx, env.student, detail.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if _, err := env.svc.Get(ctx, env.teacher, "does-not-exist"); !errors.Is(err, ErrCourseNotFound) {
		t.Fatalf("expected ErrCourseNotFound, got %v", err)
	}
	// Courses from another organization are not visible.
	course2, err := env.svc.Create(ctx, testutil.Principal("owner", "org2", authz.RoleOwner), CreateCourseInput{Title: "Other org"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Get(ctx, env.owner, course2.ID); !errors.Is(err, ErrCourseNotFound) {
		t.Fatalf("cross-org access should be not found, got %v", err)
	}
}

func TestListVisibilityAndCourseAccess(t *testing.T) {
	env := newCourseEnv(t)
	ctx := context.Background()

	c1, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "Course 1"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "Course 2"})
	if err != nil {
		t.Fatal(err)
	}

	list, err := env.svc.List(ctx, env.student)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("student should see no course before enrolment: %+v", list)
	}

	list, err = env.svc.List(ctx, env.teacher)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[0].CanManage || !list[1].CanManage {
		t.Fatalf("teacher list unexpected: %+v", list)
	}

	if _, err := env.svc.Enrol(ctx, env.teacher, c1.ID, EnrolInput{Email: "student@example.com", Role: CourseRoleStudent}); err != nil {
		t.Fatalf("Enrol: %v", err)
	}
	list, err = env.svc.List(ctx, env.student)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != c1.ID || list[0].CanManage || !list[0].Enrolled {
		t.Fatalf("student list unexpected: %+v", list)
	}

	detail, err := env.svc.Get(ctx, env.student, c1.ID)
	if err != nil {
		t.Fatalf("Get as student: %v", err)
	}
	if detail.CanManage || !detail.Enrolled || detail.Enrolments != nil {
		t.Fatalf("student detail unexpected: %+v", detail)
	}
	if _, err := env.svc.Get(ctx, env.student, c2.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for unenrolled course, got %v", err)
	}

	// A student enrolled as teacher can manage that course only.
	if _, err := env.svc.Enrol(ctx, env.teacher, c1.ID, EnrolInput{Email: "student2@example.com", Role: CourseRoleTeacher}); err != nil {
		t.Fatal(err)
	}
	detail, err = env.svc.Get(ctx, env.student2, c1.ID)
	if err != nil || !detail.CanManage || !detail.Enrolled || len(detail.Enrolments) != 2 {
		t.Fatalf("teacher-enrolled detail unexpected: %+v err=%v", detail, err)
	}
	if _, err := env.svc.Get(ctx, env.student2, c2.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if _, err := env.svc.Update(ctx, env.student2, c1.ID, UpdateCourseInput{Title: ptr("Updated")}); err != nil {
		t.Fatalf("course teacher should update: %v", err)
	}
	if _, err := env.svc.Update(ctx, env.student2, c2.ID, UpdateCourseInput{Title: ptr("No")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if _, err := env.svc.Create(ctx, env.student2, CreateCourseInput{Title: "No"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("enrolled teacher without org capability must not create courses: %v", err)
	}

	// Teacher sees enrolments.
	detail, err = env.svc.Get(ctx, env.teacher, c1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Enrolments) != 2 {
		t.Fatalf("expected 2 enrolments: %+v", detail.Enrolments)
	}
	emails := map[string]string{}
	for _, enr := range detail.Enrolments {
		emails[enr.UserID] = enr.Email
	}
	if emails["student"] != "student@example.com" || emails["student2"] != "student2@example.com" {
		t.Fatalf("enrolment user details missing: %+v", detail.Enrolments)
	}

	list, err = env.svc.List(ctx, env.owner)
	if err != nil || len(list) != 2 {
		t.Fatalf("owner list: %+v err=%v", list, err)
	}
}

func TestEnrolValidationAndRemoval(t *testing.T) {
	env := newCourseEnv(t)
	ctx := context.Background()
	course, err := env.svc.Create(ctx, env.owner, CreateCourseInput{Title: "Course"})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		input     EnrolInput
		targetErr error
		field     string
	}{
		{"bad role", EnrolInput{Email: "student@example.com", Role: "admin"}, nil, "role"},
		{"missing email", EnrolInput{Email: " ", Role: CourseRoleStudent}, nil, "email"},
		{"unknown user", EnrolInput{Email: "nobody@example.com", Role: CourseRoleStudent}, ErrUserNotFound, ""},
		{"not org member", EnrolInput{Email: "outsider@example.com", Role: CourseRoleStudent}, ErrUserNotInOrg, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.svc.Enrol(ctx, env.owner, course.ID, tc.input)
			if tc.targetErr != nil {
				if !errors.Is(err, tc.targetErr) {
					t.Fatalf("got %v, want %v", err, tc.targetErr)
				}
				return
			}
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Fields[tc.field] == "" {
				t.Fatalf("expected validation error on %s, got %v", tc.field, err)
			}
		})
	}

	first, err := env.svc.Enrol(ctx, env.owner, course.ID, EnrolInput{Email: "Student@Example.com", Role: CourseRoleStudent})
	if err != nil {
		t.Fatal(err)
	}
	if first.Email != "student@example.com" || first.DisplayName != "Student" || first.Role != CourseRoleStudent {
		t.Fatalf("unexpected enrolment: %+v", first)
	}
	second, err := env.svc.Enrol(ctx, env.owner, course.ID, EnrolInput{Email: "student@example.com", Role: CourseRoleTeacher})
	if err != nil {
		t.Fatal(err)
	}
	if second.Role != CourseRoleTeacher || second.CreatedAt != first.CreatedAt {
		t.Fatalf("upsert should preserve created_at and update role: first=%+v second=%+v", first, second)
	}

	if err := env.svc.Unenrol(ctx, env.owner, course.ID, "student"); err != nil {
		t.Fatal(err)
	}
	// Removing a non-member is idempotent.
	if err := env.svc.Unenrol(ctx, env.owner, course.ID, "student"); err != nil {
		t.Fatalf("second unenrol: %v", err)
	}
	detail, err := env.svc.Get(ctx, env.owner, course.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Enrolments) != 0 {
		t.Fatalf("expected no enrolments: %+v", detail.Enrolments)
	}

	if err := env.svc.Unenrol(ctx, env.student, course.ID, "student2"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("student must not unenrol: %v", err)
	}
}

func TestUpdateAndDeleteCourse(t *testing.T) {
	env := newCourseEnv(t)
	ctx := context.Background()
	course, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "Old", Summary: "Summary"})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := env.svc.Update(ctx, env.teacher, course.ID, UpdateCourseInput{Title: ptr(" New ")})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Title != "New" || updated.Summary != "Summary" {
		t.Fatalf("unexpected updated course: %+v", updated)
	}
	_, err = env.svc.Update(ctx, env.teacher, course.ID, UpdateCourseInput{Title: ptr("")})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected validation error, got %v", err)
	}
	if _, err := env.svc.Update(ctx, env.student, course.ID, UpdateCourseInput{Title: ptr("No")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if err := env.svc.Delete(ctx, env.student, course.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if err := env.svc.Delete(ctx, env.teacher, course.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := env.svc.Get(ctx, env.teacher, course.ID); !errors.Is(err, ErrCourseNotFound) {
		t.Fatalf("expected course deleted, got %v", err)
	}

	var sections, resources, enrolments int
	for table, dest := range map[string]*int{"sections": &sections, "resources": &resources, "enrolments": &enrolments} {
		if err := env.svc.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	if sections != 0 || resources != 0 || enrolments != 0 {
		t.Fatalf("cascade delete failed: sections=%d resources=%d enrolments=%d", sections, resources, enrolments)
	}
}

func TestSectionsAndResources(t *testing.T) {
	env := newCourseEnv(t)
	ctx := context.Background()
	course, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "Course"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	intro := course.Sections[0]

	section, err := env.svc.CreateSection(ctx, env.teacher, course.ID, CreateSectionInput{Title: " Week 1 "})
	if err != nil {
		t.Fatalf("CreateSection: %v", err)
	}
	if section.Title != "Week 1" || section.Position != 2 {
		t.Fatalf("unexpected section: %+v", section)
	}
	_, err = env.svc.CreateSection(ctx, env.teacher, course.ID, CreateSectionInput{Title: ""})
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Fields["title"] == "" {
		t.Fatalf("expected section validation error, got %v", err)
	}
	if _, err := env.svc.CreateSection(ctx, env.student, course.ID, CreateSectionInput{Title: "No"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}

	badResources := []struct {
		name   string
		input  CreateResourceInput
		field  string
		target error
	}{
		{"bad type", CreateResourceInput{SectionID: intro.ID, Type: "video", Title: "T"}, "", nil},
		{"empty title", CreateResourceInput{SectionID: intro.ID, Type: ResourceTypePage, Title: " ", Content: "x"}, "", nil},
		{"page without content", CreateResourceInput{SectionID: intro.ID, Type: ResourceTypePage, Title: "T"}, "", nil},
		{"bad url scheme", CreateResourceInput{SectionID: intro.ID, Type: ResourceTypeURL, Title: "T", URL: "ftp://example.com"}, "", nil},
		{"url without host", CreateResourceInput{SectionID: intro.ID, Type: ResourceTypeURL, Title: "T", URL: "https://"}, "", nil},
		{"section from other course", CreateResourceInput{SectionID: other.Sections[0].ID, Type: ResourceTypePage, Title: "T", Content: "x"}, "", ErrSectionNotFound},
	}
	for _, tc := range badResources {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.svc.AddResource(ctx, env.teacher, course.ID, tc.input)
			if tc.target != nil {
				if !errors.Is(err, tc.target) {
					t.Fatalf("got %v, want %v", err, tc.target)
				}
				return
			}
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("expected ValidationError, got %v", err)
			}
		})
	}

	page, err := env.svc.AddResource(ctx, env.teacher, course.ID, CreateResourceInput{
		SectionID: intro.ID, Type: "PAGE", Title: " Notes ", Content: "  Hello  ", URL: "https://ignored.example",
	})
	if err != nil {
		t.Fatalf("AddResource page: %v", err)
	}
	if page.Type != ResourceTypePage || page.Content != "Hello" || page.URL != "" || page.Position != 1 {
		t.Fatalf("unexpected page resource: %+v", page)
	}

	link, err := env.svc.AddResource(ctx, env.teacher, course.ID, CreateResourceInput{
		SectionID: intro.ID, Type: ResourceTypeURL, Title: "Docs", URL: " https://example.com/docs ", Content: "ignored",
	})
	if err != nil {
		t.Fatalf("AddResource url: %v", err)
	}
	if link.URL != "https://example.com/docs" || link.Content != "" || link.Position != 2 {
		t.Fatalf("unexpected url resource: %+v", link)
	}

	if _, err := env.svc.AddResource(ctx, env.student, course.ID, CreateResourceInput{
		SectionID: intro.ID, Type: ResourceTypePage, Title: "No", Content: "x",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if err := env.svc.DeleteResource(ctx, env.teacher, course.ID, "missing"); !errors.Is(err, ErrResourceNotFound) {
		t.Fatalf("expected ErrResourceNotFound, got %v", err)
	}
	if err := env.svc.DeleteResource(ctx, env.student, course.ID, page.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if err := env.svc.DeleteResource(ctx, env.teacher, course.ID, page.ID); err != nil {
		t.Fatalf("DeleteResource: %v", err)
	}

	detail, err := env.svc.Get(ctx, env.teacher, course.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Sections) != 2 || len(detail.Resources) != 1 || detail.Resources[0].ID != link.ID {
		t.Fatalf("unexpected detail: %+v", detail)
	}

	actions := map[string]int{}
	for _, event := range env.recorder.events {
		actions[event.Action]++
	}
	for _, action := range []string{"section.created", "resource.created", "resource.deleted"} {
		if actions[action] == 0 {
			t.Errorf("missing audit event %s in %+v", action, actions)
		}
	}
}

func TestServiceAuditDefaultsToNopAndClock(t *testing.T) {
	db := testutil.DB(t, Migrations()...)
	store, err := filestore.New(filepath.Join(t.TempDir(), "files"))
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, fakeUsers{}, fakeOrgs{}, nil, store, ImageOptions{})
	if svc.now == nil {
		t.Fatal("clock should be initialized")
	}
	_ = time.Now()
}

func ptr(s string) *string { return &s }

func testPNG(t *testing.T) []byte {
	t.Helper()
	return testPNGSize(t, 2, 2)
}

func testPNGSize(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if (x+y)%2 == 0 {
				img.Set(x, y, color.RGBA{R: 255, A: 255})
			} else {
				img.Set(x, y, color.RGBA{G: 255, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUploadImageVariants(t *testing.T) {
	env := newCourseEnv(t)
	env.svc.images = ImageOptions{MaxDimension: 800, ThumbnailDimension: 200}
	ctx := context.Background()
	course, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "Course"})
	if err != nil {
		t.Fatal(err)
	}
	intro := course.Sections[0]
	original := testPNGSize(t, 1000, 500)

	resource, err := env.svc.UploadImageResource(ctx, env.teacher, course.ID, UploadImageInput{
		SectionID: intro.ID, Title: "Large", FileName: "large.png", Data: original,
	})
	if err != nil {
		t.Fatalf("UploadImageResource: %v", err)
	}
	if resource.MimeType != "image/png" || resource.FileSize != len(original) {
		t.Fatalf("unexpected original metadata: %+v", resource)
	}
	if resource.ResizedMime != "image/png" || resource.ResizedSize == 0 ||
		resource.ThumbnailMime != "image/png" || resource.ThumbnailSize == 0 {
		t.Fatalf("expected generated variants: %+v", resource)
	}

	checkVariant := func(size string, wantW, wantH int, wantMime string) {
		t.Helper()
		res, reader, err := env.svc.GetImage(ctx, env.teacher, course.ID, resource.ID, size)
		if err != nil {
			t.Fatalf("GetImage %s: %v", size, err)
		}
		data, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		if res.MimeType != wantMime || res.FileSize != len(data) {
			t.Fatalf("GetImage %s metadata: %+v", size, res)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("decode %s: %v", size, err)
		}
		if cfg.Width != wantW || cfg.Height != wantH {
			t.Fatalf("GetImage %s dimensions = %dx%d, want %dx%d", size, cfg.Width, cfg.Height, wantW, wantH)
		}
	}
	checkVariant("original", 1000, 500, "image/png")
	checkVariant("", 800, 400, "image/png")
	checkVariant("large", 800, 400, "image/png")
	checkVariant("thumb", 200, 100, "image/png")

	if _, _, err := env.svc.GetImage(ctx, env.teacher, course.ID, resource.ID, "huge"); err == nil {
		t.Fatal("expected invalid size validation error")
	}

	if err := env.svc.DeleteResource(ctx, env.teacher, course.ID, resource.ID); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{resource.ID, resizedKey(resource.ID), thumbKey(resource.ID)} {
		if _, err := env.store.Open(ctx, key); err == nil {
			t.Errorf("variant %q should be deleted", key)
		}
	}
}

func TestProcessImageJPEG(t *testing.T) {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 400, 200))
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	variants, err := processImage(buf.Bytes(), 100, 50)
	if err != nil {
		t.Fatalf("processImage: %v", err)
	}
	if variants.mimeType != "image/jpeg" || variants.resizedMime != "image/jpeg" ||
		variants.thumbMime != "image/jpeg" {
		t.Fatalf("unexpected jpeg variants: %+v", variants)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(variants.resized))
	if err != nil || cfg.Width != 100 || cfg.Height != 50 {
		t.Fatalf("resized config = %+v err=%v", cfg, err)
	}
	cfg, _, err = image.DecodeConfig(bytes.NewReader(variants.thumb))
	if err != nil || cfg.Width != 50 || cfg.Height != 25 {
		t.Fatalf("thumb config = %+v err=%v", cfg, err)
	}
	if _, err := processImage([]byte("not an image"), 100, 50); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestUploadImageResource(t *testing.T) {
	env := newCourseEnv(t)
	ctx := context.Background()
	course, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "Course"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := env.svc.Create(ctx, env.teacher, CreateCourseInput{Title: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	intro := course.Sections[0]
	data := testPNG(t)

	if _, err := env.svc.UploadImageResource(ctx, env.student, course.ID, UploadImageInput{
		SectionID: intro.ID, Title: "Pic", FileName: "pic.png", Data: data,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	cases := []struct {
		name  string
		input UploadImageInput
		field string
	}{
		{"empty title", UploadImageInput{SectionID: intro.ID, Title: " ", FileName: "pic.png", Data: data}, "title"},
		{"empty file", UploadImageInput{SectionID: intro.ID, Title: "Pic", FileName: "pic.png"}, "file"},
		{"invalid image", UploadImageInput{SectionID: intro.ID, Title: "Pic", FileName: "bad.png", Data: []byte("not an image")}, "file"},
		{"too large", UploadImageInput{SectionID: intro.ID, Title: "Pic", FileName: "big.png", Data: bytes.Repeat([]byte("a"), maxImageBytes+1)}, "file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.svc.UploadImageResource(ctx, env.teacher, course.ID, tc.input)
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Fields[tc.field] == "" {
				t.Fatalf("expected validation on %s, got %v", tc.field, err)
			}
		})
	}
	if _, err := env.svc.UploadImageResource(ctx, env.teacher, course.ID, UploadImageInput{
		SectionID: other.Sections[0].ID, Title: "Pic", FileName: "pic.png", Data: data,
	}); !errors.Is(err, ErrSectionNotFound) {
		t.Fatalf("expected ErrSectionNotFound, got %v", err)
	}

	resource, err := env.svc.UploadImageResource(ctx, env.teacher, course.ID, UploadImageInput{
		SectionID: intro.ID, Title: "  Diagram  ", FileName: "photo.png", Data: data,
	})
	if err != nil {
		t.Fatalf("UploadImageResource: %v", err)
	}
	if resource.Type != ResourceTypeImage || resource.Title != "Diagram" || resource.MimeType != "image/png" ||
		resource.FileName != "photo.png" || resource.FileSize != len(data) || resource.Position != 1 ||
		resource.Content != "" || resource.URL != "" {
		t.Fatalf("unexpected image resource: %+v", resource)
	}

	// Not yet enrolled: forbidden. Managers always have access.
	if _, _, err := env.svc.GetImage(ctx, env.student, course.ID, resource.ID, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden before enrolment, got %v", err)
	}
	if _, err := env.svc.Enrol(ctx, env.teacher, course.ID, EnrolInput{Email: "student@example.com", Role: CourseRoleStudent}); err != nil {
		t.Fatal(err)
	}
	res, reader, err := env.svc.GetImage(ctx, env.student, course.ID, resource.ID, "")
	if err != nil {
		t.Fatalf("GetImage: %v", err)
	}
	got := make([]byte, len(data))
	if _, err := reader.Read(got); err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	if res.MimeType != "image/png" || !bytes.Equal(got, data) {
		t.Fatalf("unexpected image stream")
	}

	// Non-image resources cannot be fetched as images.
	page, err := env.svc.AddResource(ctx, env.teacher, course.ID, CreateResourceInput{
		SectionID: intro.ID, Type: ResourceTypePage, Title: "Page", Content: "text",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.svc.GetImage(ctx, env.teacher, course.ID, page.ID, ""); !errors.Is(err, ErrResourceNotFound) {
		t.Fatalf("expected ErrResourceNotFound for page resource, got %v", err)
	}
	if err := env.svc.DeleteResource(ctx, env.teacher, course.ID, resource.ID); err != nil {
		t.Fatalf("DeleteResource: %v", err)
	}
	if _, _, err := env.svc.GetImage(ctx, env.teacher, course.ID, resource.ID, ""); !errors.Is(err, ErrResourceNotFound) {
		t.Fatalf("expected ErrResourceNotFound after delete, got %v", err)
	}
	if _, err := env.store.Open(ctx, resource.ID); err == nil {
		t.Fatal("image file should be deleted")
	}

	// Deleting a course deletes its image files.
	second, err := env.svc.UploadImageResource(ctx, env.teacher, course.ID, UploadImageInput{
		SectionID: intro.ID, Title: "Second", FileName: "second.png", Data: data,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Delete(ctx, env.teacher, course.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.Open(ctx, second.ID); err == nil {
		t.Fatal("course deletion should remove image files")
	}
}
