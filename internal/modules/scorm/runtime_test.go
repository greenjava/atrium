package scorm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const multiSCOManifest = `<?xml version="1.0" encoding="UTF-8"?>
<manifest identifier="multi" xmlns="http://www.imsproject.org/xsd/imscp_rootv1p1p2">
  <metadata><schemaversion>2004 4th Edition</schemaversion></metadata>
  <organizations default="ORG-1">
    <organization identifier="ORG-1">
      <title>Multi SCO Course</title>
      <item identifier="MODULE-1"><title>Module 1</title>
        <item identifier="SCO-1" identifierref="RES-1"><title>Lesson One</title></item>
        <item identifier="SCO-2" identifierref="RES-2"><title>Lesson Two</title></item>
      </item>
      <item identifier="SCO-3" identifierref="RES-3"><title>Lesson Three</title></item>
    </organization>
  </organizations>
  <resources>
    <resource identifier="RES-1" type="webcontent" href="one/index.html"/>
    <resource identifier="RES-2" type="sco" href="two/index.html"/>
    <resource identifier="RES-3" type="webcontent" href="three/index.html"/>
  </resources>
</manifest>`

func multiSCOPackage(t *testing.T) []byte {
	t.Helper()
	return zipPackage(t, map[string]string{
		"imsmanifest.xml":  multiSCOManifest,
		"one/index.html":   "<html>one</html>",
		"two/index.html":   "<html>two</html>",
		"three/index.html": "<html>three</html>",
	})
}

func TestSCORMMultiItemNavigationAndRuntime(t *testing.T) {
	svc, _, teacher, student, outsider := newTestService(t)
	ctx := context.Background()
	pkg, err := svc.Upload(ctx, teacher, "course1", "", multiSCOPackage(t))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if pkg.Title != "Multi SCO Course" || pkg.Version != "2004 4th Edition" ||
		pkg.LaunchPath != "one/index.html" || len(pkg.Items) != 2 {
		t.Fatalf("unexpected package: %+v", pkg)
	}
	if pkg.Items[0].ID != "MODULE-1" || pkg.Items[0].LaunchPath != "" || len(pkg.Items[0].Items) != 2 ||
		pkg.Items[0].Items[0].ID != "SCO-1" || pkg.Items[0].Items[0].LaunchPath != "one/index.html" ||
		pkg.Items[0].Items[1].ID != "SCO-2" || pkg.Items[1].ID != "SCO-3" ||
		pkg.Items[1].LaunchPath != "three/index.html" {
		t.Fatalf("unexpected table of contents: %+v", pkg.Items)
	}
	listed, err := svc.List(ctx, student, "course1")
	if err != nil || len(listed) != 1 || len(listed[0].Items) != 2 {
		t.Fatalf("List should return items: %+v err=%v", listed, err)
	}

	launch, err := svc.Launch(ctx, student, pkg.ID, "")
	if err != nil || launch.Item.ID != "SCO-1" || launch.Item.LaunchPath != "one/index.html" || len(launch.Initial) != 0 {
		t.Fatalf("default Launch: %+v err=%v", launch, err)
	}
	launch2, err := svc.Launch(ctx, student, pkg.ID, "SCO-2")
	if err != nil || launch2.Item.LaunchPath != "two/index.html" {
		t.Fatalf("item Launch: %+v err=%v", launch2, err)
	}
	if _, err := svc.Launch(ctx, student, pkg.ID, "MODULE-1"); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("container launch: expected item not found, got %v", err)
	}
	if _, err := svc.Launch(ctx, student, pkg.ID, "missing"); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("missing launch: expected item not found, got %v", err)
	}
	if _, err := svc.Launch(ctx, outsider, pkg.ID, "SCO-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("outsider launch: expected forbidden, got %v", err)
	}

	first, err := svc.UpsertItemAttempt(ctx, student, pkg.ID, "SCO-1", ItemAttemptInput{
		Status: "passed", Score: 10, MaxScore: 10,
		LessonLocation: "page-3", SuspendData: `{"page":3}`, SessionTimeSeconds: 120,
		CmiData: map[string]string{
			"cmi.location":          "page-3",
			"cmi.suspend_data":      `{"page":3}`,
			"cmi.interactions.0.id": "q1",
			"cmi.core.session_time": "00:02:00",
		},
	})
	if err != nil {
		t.Fatalf("UpsertItemAttempt SCO-1: %v", err)
	}
	if first.Status != "passed" || first.Score != 10 || first.LessonLocation != "page-3" || first.CmiData["cmi.interactions.0.id"] != "q1" {
		t.Fatalf("unexpected item attempt: %+v", first)
	}
	gotItem, err := svc.GetItemAttempt(ctx, student, pkg.ID, "SCO-1")
	if err != nil || gotItem.Status != "passed" || gotItem.SuspendData != `{"page":3}` || gotItem.SessionTimeSeconds != 120 {
		t.Fatalf("GetItemAttempt: %+v err=%v", gotItem, err)
	}
	if _, err := svc.GetItemAttempt(ctx, outsider, pkg.ID, "SCO-1"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("outsider GetItemAttempt: expected forbidden, got %v", err)
	}

	resume, err := svc.Launch(ctx, student, pkg.ID, "SCO-1")
	if err != nil {
		t.Fatalf("resume Launch: %v", err)
	}
	if resume.Initial["cmi.interactions.0.id"] != "q1" || resume.Initial["cmi.core.lesson_location"] != "page-3" ||
		resume.Initial["cmi.location"] != "page-3" || resume.Initial["cmi.suspend_data"] != `{"page":3}` {
		t.Fatalf("unexpected resume CMI: %+v", resume.Initial)
	}
	if _, exists := resume.Initial["cmi.core.session_time"]; exists {
		t.Fatalf("session_time must not be restored: %+v", resume.Initial)
	}

	attempt, err := svc.GetAttempt(ctx, student, pkg.ID)
	if err != nil || attempt.Status != "incomplete" || attempt.Score != 10 || attempt.MaxScore != 10 ||
		len(attempt.Items) != 1 || attempt.Items[0].ItemID != "SCO-1" {
		t.Fatalf("package attempt after first item: %+v err=%v", attempt, err)
	}
	if _, err := svc.UpsertItemAttempt(ctx, student, pkg.ID, "SCO-2", ItemAttemptInput{
		Status: "completed", Score: 5, MaxScore: 10,
	}); err != nil {
		t.Fatalf("SCO-2: %v", err)
	}
	attempt, _ = svc.GetAttempt(ctx, student, pkg.ID)
	if attempt.Status != "incomplete" || attempt.Score != 15 || attempt.MaxScore != 20 {
		t.Fatalf("package attempt after second item: %+v", attempt)
	}
	if _, err := svc.UpsertItemAttempt(ctx, student, pkg.ID, "SCO-3", ItemAttemptInput{
		Status: "passed", Score: 8, MaxScore: 10,
	}); err != nil {
		t.Fatalf("SCO-3: %v", err)
	}
	attempt, _ = svc.GetAttempt(ctx, student, pkg.ID)
	if attempt.Status != "passed" || attempt.Score != 23 || attempt.MaxScore != 30 || len(attempt.Items) != 3 {
		t.Fatalf("package attempt after all items: %+v", attempt)
	}
	if _, err := svc.UpsertItemAttempt(ctx, student, pkg.ID, "SCO-2", ItemAttemptInput{
		Status: "failed", Score: 5, MaxScore: 10,
	}); err != nil {
		t.Fatalf("SCO-2 failed: %v", err)
	}
	attempt, _ = svc.GetAttempt(ctx, student, pkg.ID)
	if attempt.Status != "failed" {
		t.Fatalf("package attempt should roll up failure: %+v", attempt)
	}
	attempts, err := svc.ListAttempts(ctx, teacher, pkg.ID)
	if err != nil || len(attempts) != 1 || attempts[0].Status != "failed" {
		t.Fatalf("ListAttempts: %+v err=%v", attempts, err)
	}
}

func TestSCORMItemAttemptValidation(t *testing.T) {
	svc, _, teacher, student, _ := newTestService(t)
	ctx := context.Background()
	pkg, err := svc.Upload(ctx, teacher, "course1", "", multiSCOPackage(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertItemAttempt(ctx, student, pkg.ID, "SCO-1", ItemAttemptInput{Status: "bad"}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("invalid status: expected ErrInvalidStatus, got %v", err)
	}
	if _, err := svc.UpsertItemAttempt(ctx, student, pkg.ID, "missing", ItemAttemptInput{Status: "incomplete"}); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("missing item: expected ErrItemNotFound, got %v", err)
	}
	tooManyCMI := map[string]string{}
	for i := 0; i < maxCMIKeys+1; i++ {
		tooManyCMI["cmi.extra."+strings.Repeat("a", i%5)+string(rune('a'+i%26))+string(rune('a'+(i/26)%26))+string(rune('a'+(i/676)%26))] = "x"
	}
	largeTotal := map[string]string{
		"cmi.one": strings.Repeat("x", 60000),
		"cmi.two": strings.Repeat("y", 60000),
		"cmi.3":   strings.Repeat("z", 60000),
	}
	cases := []struct {
		name  string
		input ItemAttemptInput
		field string
	}{
		{"score negative", ItemAttemptInput{Status: "incomplete", Score: -1}, "score"},
		{"score above max", ItemAttemptInput{Status: "completed", Score: 11, MaxScore: 10}, "score"},
		{"max score too high", ItemAttemptInput{Status: "completed", Score: 1, MaxScore: 10001}, "max_score"},
		{"lesson location too long", ItemAttemptInput{Status: "incomplete", LessonLocation: strings.Repeat("é", 1001)}, "lesson_location"},
		{"suspend data too large", ItemAttemptInput{Status: "incomplete", SuspendData: strings.Repeat("x", maxSuspendDataBytes+1)}, "suspend_data"},
		{"session time negative", ItemAttemptInput{Status: "incomplete", SessionTimeSeconds: -1}, "session_time_seconds"},
		{"session time too high", ItemAttemptInput{Status: "incomplete", SessionTimeSeconds: maxSessionSeconds + 1}, "session_time_seconds"},
		{"bad cmi key", ItemAttemptInput{Status: "incomplete", CmiData: map[string]string{"bad key": "x"}}, "cmi_data"},
		{"too many cmi keys", ItemAttemptInput{Status: "incomplete", CmiData: tooManyCMI}, "cmi_data"},
		{"cmi value too large", ItemAttemptInput{Status: "incomplete", CmiData: map[string]string{"cmi.big": strings.Repeat("x", maxCMIValueBytes+1)}}, "cmi_data"},
		{"cmi total too large", ItemAttemptInput{Status: "incomplete", CmiData: largeTotal}, "cmi_data"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.UpsertItemAttempt(ctx, student, pkg.ID, "SCO-1", tc.input)
			var validation *ValidationError
			if !errors.As(err, &validation) || validation.Fields[tc.field] == "" {
				t.Fatalf("expected validation error on %s, got %v", tc.field, err)
			}
		})
	}
}

func TestSCORMPackageWithoutOrganizationItems(t *testing.T) {
	svc, _, teacher, student, _ := newTestService(t)
	ctx := context.Background()
	manifest := `<?xml version="1.0"?><manifest identifier="m" xmlns="http://www.imsproject.org/xsd/imscp_rootv1p1p2">
<metadata><schemaversion>1.2</schemaversion></metadata>
<organizations default="o1"><organization identifier="o1"><title>Fallback</title></organization></organizations>
<resources><resource identifier="r1" type="webcontent" href="content/index.html"/></resources></manifest>`
	pkg, err := svc.Upload(ctx, teacher, "course1", "", zipPackage(t, map[string]string{
		"imsmanifest.xml":    manifest,
		"content/index.html": "<html>fallback</html>",
	}))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if pkg.LaunchPath != "content/index.html" || len(pkg.Items) != 1 ||
		pkg.Items[0].ID != "r1" || pkg.Items[0].LaunchPath != "content/index.html" {
		t.Fatalf("unexpected fallback items: %+v", pkg)
	}
	launch, err := svc.Launch(ctx, student, pkg.ID, "")
	if err != nil || launch.Item.ID != "r1" {
		t.Fatalf("fallback launch: %+v err=%v", launch, err)
	}
}
