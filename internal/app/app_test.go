package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	platformbackup "github.com/jwaechter/atrium/internal/platform/backup"

	"github.com/jwaechter/atrium/internal/platform/config"
	"github.com/jwaechter/atrium/internal/platform/mailer"
	"github.com/jwaechter/atrium/internal/platform/testutil"
	"github.com/jwaechter/atrium/internal/platform/totp"
)

type response struct {
	status int
	raw    []byte
	data   map[string]any
}

type testClient struct {
	t      *testing.T
	base   string
	client *http.Client
	csrf   string
}

func newTestClient(t *testing.T, base string) *testClient {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &testClient{t: t, base: base, client: &http.Client{Jar: jar}}
}

func (c *testClient) do(method, path string, payload any, sendCSRF bool, csrfOverride *string) response {
	c.t.Helper()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			c.t.Fatal(err)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if sendCSRF {
		token := c.csrf
		if csrfOverride != nil {
			token = *csrfOverride
		}
		if token != "" {
			req.Header.Set("X-CSRF-Token", token)
		}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	out := response{status: resp.StatusCode, raw: raw}
	if len(raw) > 0 && strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		_ = json.Unmarshal(raw, &out.data)
	}
	return out
}

func (c *testClient) get(path string) response {
	return c.do(http.MethodGet, path, nil, false, nil)
}

func (c *testClient) post(path string, payload any) response {
	return c.do(http.MethodPost, path, payload, true, nil)
}

func (c *testClient) patch(path string, payload any) response {
	return c.do(http.MethodPatch, path, payload, true, nil)
}

func (c *testClient) put(path string, payload any) response {
	return c.do(http.MethodPut, path, payload, true, nil)
}

func (c *testClient) delete(path string) response {
	return c.do(http.MethodDelete, path, nil, true, nil)
}

func (c *testClient) upload(path, sectionID, title, filename string, data []byte) response {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("section_id", sectionID); err != nil {
		c.t.Fatal(err)
	}
	if err := mw.WriteField("title", title); err != nil {
		c.t.Fatal(err)
	}
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		c.t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		c.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, &buf)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-CSRF-Token", c.csrf)
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	out := response{status: resp.StatusCode, raw: raw}
	if len(raw) > 0 && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		_ = json.Unmarshal(raw, &out.data)
	}
	return out
}

func (c *testClient) uploadFile(path, filename string, data []byte) response {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		c.t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		c.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, &buf)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-CSRF-Token", c.csrf)
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	out := response{status: resp.StatusCode, raw: raw}
	if len(raw) > 0 && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		_ = json.Unmarshal(raw, &out.data)
	}
	return out
}

func (c *testClient) setCSRF(resp response) {
	c.t.Helper()
	token, _ := resp.data["csrf_token"].(string)
	if token == "" {
		c.t.Fatalf("missing csrf_token in response: %s", resp.raw)
	}
	c.csrf = token
}

func newTestServer(t *testing.T) (*httptest.Server, *App) {
	t.Helper()
	return newTestServerWithPlugins(t)
}

func newTestServerWithPlugins(t *testing.T, pluginNames ...string) (*httptest.Server, *App) {
	t.Helper()
	return newTestServerWithPluginsAndMailer(t, nil, pluginNames...)
}

func newTestServerWithPluginsAndMailer(t *testing.T, mailClient mailer.Mailer, pluginNames ...string) (*httptest.Server, *App) {
	t.Helper()
	return newTestServerWithConfig(t, mailClient, nil, pluginNames...)
}

func newTestServerWithConfig(t *testing.T, mailClient mailer.Mailer, mutate func(*config.Config), pluginNames ...string) (*httptest.Server, *App) {
	t.Helper()
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	if len(pluginNames) > 0 {
		if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range pluginNames {
			copyDir(t, filepath.Join("..", "..", "examples", "plugins", name), filepath.Join(pluginsDir, name))
		}
	}
	dbDriver := "sqlite"
	dbDSN := filepath.Join(t.TempDir(), "atrium.db")
	if baseDSN := os.Getenv("ATRIUM_TEST_POSTGRES_DSN"); baseDSN != "" {
		dbDriver = "postgres"
		dbDSN = testutil.PostgresTestDSN(t, baseDSN)
	}
	cfg := config.Config{
		Addr:             ":0",
		DBDriver:         dbDriver,
		DBDSN:            dbDSN,
		BcryptCost:       4,
		SessionTTL:       time.Hour,
		CookieSecure:     false,
		LogLevel:         slog.LevelError,
		PluginsDir:       pluginsDir,
		PluginDataDir:    filepath.Join(t.TempDir(), "plugin-data"),
		PluginTimeout:    3 * time.Second,
		FilesDir:         filepath.Join(t.TempDir(), "files"),
		FilesDriver:      "local",
		S3Region:         "us-east-1",
		ImageMaxDim:      1600,
		ImageThumbDim:    320,
		SMTPPort:         587,
		SMTPFrom:         "no-reply@example.test",
		PublicURL:        "http://localhost:8080",
		OIDCLabel:        "SSO",
		AuthRateLimit:    60,
		BackupDir:        "",
		BackupInterval:   24 * time.Hour,
		BackupRetention:  7,
		JobsPollInterval: 0,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	application, err := NewWithMailer(context.Background(), cfg, logger, mailClient)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		server.Close()
		_ = application.Close()
	})
	return server, application
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			copyDir(t, srcPath, dstPath)
			continue
		}
		raw, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dstPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func expectStatus(t *testing.T, resp response, want int) {
	t.Helper()
	if resp.status != want {
		t.Fatalf("status = %d, want %d; body=%s", resp.status, want, resp.raw)
	}
}

func errorCode(t *testing.T, resp response) string {
	t.Helper()
	errObj, _ := resp.data["error"].(map[string]any)
	code, _ := errObj["code"].(string)
	return code
}

func errorFields(t *testing.T, resp response) map[string]any {
	t.Helper()
	errObj, _ := resp.data["error"].(map[string]any)
	fields, _ := errObj["fields"].(map[string]any)
	return fields
}

func TestHealthMetaAndSPA(t *testing.T) {
	server, _ := newTestServer(t)
	client := newTestClient(t, server.URL)

	health := client.get("/healthz")
	expectStatus(t, health, http.StatusOK)
	if health.data["status"] != "ok" {
		t.Fatalf("unexpected health: %s", health.raw)
	}

	meta := client.get("/api/v1/meta")
	expectStatus(t, meta, http.StatusOK)
	if meta.data["name"] != "Atrium" {
		t.Fatalf("unexpected meta: %s", meta.raw)
	}
	modules, _ := meta.data["modules"].([]any)
	ids := map[string]bool{}
	for _, m := range modules {
		if obj, ok := m.(map[string]any); ok {
			if id, ok := obj["id"].(string); ok {
				ids[id] = true
			}
		}
	}
	for _, want := range []string{"identity", "orgs", "courses", "audit", "plugins", "announcements", "assignments", "quizzes", "gradebook", "groups", "forums", "calendar", "jobs", "backup", "reports", "scorm", "lti", "notifications", "files", "completion", "scim", "webhooks", "search"} {
		if !ids[want] {
			t.Errorf("module %q missing from meta: %v", want, ids)
		}
	}

	spa := client.get("/")
	expectStatus(t, spa, http.StatusOK)
	if !strings.Contains(string(spa.raw), `<div id="root">`) {
		t.Fatalf("SPA index not served: %s", spa.raw)
	}
	nested := client.get("/courses/abc")
	expectStatus(t, nested, http.StatusOK)
	if !strings.Contains(string(nested.raw), `<div id="root">`) {
		t.Fatalf("SPA fallback not served: %s", nested.raw)
	}
	missingAsset := client.get("/assets/does-not-exist.js")
	expectStatus(t, missingAsset, http.StatusNotFound)

	unknownAPI := client.get("/api/v1/does-not-exist")
	expectStatus(t, unknownAPI, http.StatusNotFound)
	if code := errorCode(t, unknownAPI); code != "not_found" {
		t.Fatalf("unexpected API 404 code: %q", code)
	}
}

func TestHTTPApplicationFlow(t *testing.T) {
	server, _ := newTestServer(t)
	anon := newTestClient(t, server.URL)

	unauth := anon.get("/api/v1/courses")
	expectStatus(t, unauth, http.StatusUnauthorized)
	if code := errorCode(t, unauth); code != "auth.required" {
		t.Fatalf("unexpected error code %q", code)
	}

	invalid := anon.post("/api/v1/auth/register", map[string]any{
		"email": "not-an-email", "password": "short", "display_name": "",
	})
	expectStatus(t, invalid, http.StatusBadRequest)
	if code := errorCode(t, invalid); code != "validation_error" {
		t.Fatalf("unexpected validation code %q", code)
	}
	fields := errorFields(t, invalid)
	for _, field := range []string{"email", "password", "display_name"} {
		if _, ok := fields[field]; !ok {
			t.Errorf("missing validation field %q: %v", field, fields)
		}
	}

	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)

	me := alice.get("/api/v1/auth/me")
	expectStatus(t, me, http.StatusOK)
	if me.data["role"] != "owner" || me.data["org_id"] != "org_default" {
		t.Fatalf("first user should be owner: %s", me.raw)
	}

	// Missing and wrong CSRF tokens are rejected on mutations.
	noCSRF := alice.do(http.MethodPost, "/api/v1/courses", map[string]any{"title": "X"}, true, ptr(""))
	expectStatus(t, noCSRF, http.StatusForbidden)
	if code := errorCode(t, noCSRF); code != "csrf.invalid" {
		t.Fatalf("expected csrf.invalid, got %q", code)
	}
	badCSRF := alice.do(http.MethodPost, "/api/v1/courses", map[string]any{"title": "X"}, true, ptr("wrong"))
	expectStatus(t, badCSRF, http.StatusForbidden)

	created := alice.post("/api/v1/courses", map[string]any{"title": " Biology ", "summary": "Cells"})
	expectStatus(t, created, http.StatusCreated)
	courseID, _ := created.data["id"].(string)
	if courseID == "" || created.data["title"] != "Biology" || created.data["can_manage"] != true {
		t.Fatalf("unexpected course response: %s", created.raw)
	}
	sections, _ := created.data["sections"].([]any)
	if len(sections) != 1 {
		t.Fatalf("expected default section, got %s", created.raw)
	}

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobMe := bob.get("/api/v1/auth/me")
	expectStatus(t, bobMe, http.StatusOK)
	if bobMe.data["role"] != "student" {
		t.Fatalf("second user should be student: %s", bobMe.raw)
	}

	forbiddenCreate := bob.post("/api/v1/courses", map[string]any{"title": "Nope"})
	expectStatus(t, forbiddenCreate, http.StatusForbidden)
	if code := errorCode(t, forbiddenCreate); code != "forbidden" {
		t.Fatalf("unexpected code %q", code)
	}
	bobList := bob.get("/api/v1/courses")
	expectStatus(t, bobList, http.StatusOK)
	if list, _ := bobList.data["courses"].([]any); len(list) != 0 {
		t.Fatalf("student should have no courses: %s", bobList.raw)
	}
	bobCourse := bob.get("/api/v1/courses/" + courseID)
	expectStatus(t, bobCourse, http.StatusForbidden)

	enrol := alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	})
	expectStatus(t, enrol, http.StatusCreated)
	if enrol.data["email"] != "bob@example.com" {
		t.Fatalf("unexpected enrolment: %s", enrol.raw)
	}

	bobList = bob.get("/api/v1/courses")
	expectStatus(t, bobList, http.StatusOK)
	courses, _ := bobList.data["courses"].([]any)
	if len(courses) != 1 {
		t.Fatalf("expected enrolled course: %s", bobList.raw)
	}
	summary := courses[0].(map[string]any)
	if summary["enrolled"] != true || summary["can_manage"] != false {
		t.Fatalf("unexpected course summary: %s", bobList.raw)
	}

	bobCourse = bob.get("/api/v1/courses/" + courseID)
	expectStatus(t, bobCourse, http.StatusOK)
	if bobCourse.data["can_manage"] != false || bobCourse.data["enrolled"] != true {
		t.Fatalf("unexpected student course detail: %s", bobCourse.raw)
	}
	if _, hasEnrolments := bobCourse.data["enrolments"]; hasEnrolments {
		t.Fatalf("student should not receive enrolment list: %s", bobCourse.raw)
	}

	section := alice.post("/api/v1/courses/"+courseID+"/sections", map[string]any{"title": "Week 1"})
	expectStatus(t, section, http.StatusCreated)
	sectionID, _ := section.data["id"].(string)
	if sectionID == "" || section.data["position"] != float64(2) {
		t.Fatalf("unexpected section: %s", section.raw)
	}
	page := alice.post("/api/v1/courses/"+courseID+"/resources", map[string]any{
		"section_id": sectionID, "type": "page", "title": "Reading", "content": "Chapter 1",
	})
	expectStatus(t, page, http.StatusCreated)
	link := alice.post("/api/v1/courses/"+courseID+"/resources", map[string]any{
		"section_id": sectionID, "type": "url", "title": "Reference", "url": "https://example.com",
	})
	expectStatus(t, link, http.StatusCreated)

	bobCourse = bob.get("/api/v1/courses/" + courseID)
	expectStatus(t, bobCourse, http.StatusOK)
	if resources, _ := bobCourse.data["resources"].([]any); len(resources) != 2 {
		t.Fatalf("student should see resources: %s", bobCourse.raw)
	}

	forbiddenActions := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/courses/" + courseID + "/sections", map[string]any{"title": "No"}},
		{http.MethodPost, "/api/v1/courses/" + courseID + "/resources", map[string]any{"section_id": sectionID, "type": "page", "title": "No", "content": "x"}},
		{http.MethodPatch, "/api/v1/courses/" + courseID, map[string]any{"title": "No"}},
		{http.MethodDelete, "/api/v1/courses/" + courseID, nil},
		{http.MethodPost, "/api/v1/courses/" + courseID + "/enrolments", map[string]any{"email": "alice@example.com", "role": "student"}},
	}
	for _, action := range forbiddenActions {
		resp := bob.do(action.method, action.path, action.body, true, nil)
		expectStatus(t, resp, http.StatusForbidden)
	}
	bobAudit := bob.get("/api/v1/audit/events")
	expectStatus(t, bobAudit, http.StatusForbidden)

	aliceAudit := alice.get("/api/v1/audit/events")
	expectStatus(t, aliceAudit, http.StatusOK)
	events, _ := aliceAudit.data["events"].([]any)
	seen := map[string]bool{}
	for _, event := range events {
		if obj, ok := event.(map[string]any); ok {
			if action, ok := obj["action"].(string); ok {
				seen[action] = true
			}
		}
	}
	for _, action := range []string{"course.created", "enrolment.created", "section.created", "resource.created"} {
		if !seen[action] {
			t.Errorf("missing audit action %q in %s", action, aliceAudit.raw)
		}
	}

	unenrol := alice.delete("/api/v1/courses/" + courseID + "/enrolments/" + "bob-id-placeholder")
	expectStatus(t, unenrol, http.StatusNoContent)
	// Look up Bob's actual id from the course enrolments.
	aliceCourse := alice.get("/api/v1/courses/" + courseID)
	expectStatus(t, aliceCourse, http.StatusOK)
	enrolments, _ := aliceCourse.data["enrolments"].([]any)
	if len(enrolments) != 1 {
		t.Fatalf("expected one enrolment: %s", aliceCourse.raw)
	}
	bobID, _ := enrolments[0].(map[string]any)["user_id"].(string)
	expectStatus(t, alice.delete("/api/v1/courses/"+courseID+"/enrolments/"+bobID), http.StatusNoContent)
	expectStatus(t, bob.get("/api/v1/courses/"+courseID), http.StatusForbidden)

	expectStatus(t, bob.post("/api/v1/auth/logout", nil), http.StatusNoContent)
	expectStatus(t, bob.get("/api/v1/auth/me"), http.StatusUnauthorized)
	badLogin := bob.post("/api/v1/auth/login", map[string]any{"email": "bob@example.com", "password": "wrong-password"})
	expectStatus(t, badLogin, http.StatusUnauthorized)
	if code := errorCode(t, badLogin); code != "auth.invalid_credentials" {
		t.Fatalf("unexpected login error %q", code)
	}
	login := bob.post("/api/v1/auth/login", map[string]any{"email": "bob@example.com", "password": "password123"})
	expectStatus(t, login, http.StatusOK)
	bob.setCSRF(login)
	expectStatus(t, bob.get("/api/v1/auth/me"), http.StatusOK)

	expectStatus(t, alice.post("/api/v1/auth/logout", nil), http.StatusNoContent)
	expectStatus(t, alice.get("/api/v1/auth/me"), http.StatusUnauthorized)
}

func TestCreateAdminCommand(t *testing.T) {
	server, application := newTestServer(t)
	ctx := context.Background()
	if err := application.CreateAdmin(ctx, "root@example.com", "password123", "Root"); err != nil {
		t.Fatalf("CreateAdmin first: %v", err)
	}

	client := newTestClient(t, server.URL)
	login := client.post("/api/v1/auth/login", map[string]any{"email": "root@example.com", "password": "password123"})
	expectStatus(t, login, http.StatusOK)
	client.setCSRF(login)
	me := client.get("/api/v1/auth/me")
	expectStatus(t, me, http.StatusOK)
	if me.data["role"] != "owner" {
		t.Fatalf("expected owner role: %s", me.raw)
	}

	// Register a normal user, then promote them with CreateAdmin.
	other := newTestClient(t, server.URL)
	reg := other.post("/api/v1/auth/register", map[string]any{
		"email": "user@example.com", "password": "password123", "display_name": "User",
	})
	expectStatus(t, reg, http.StatusCreated)
	other.setCSRF(reg)
	otherMe := other.get("/api/v1/auth/me")
	if otherMe.data["role"] != "student" {
		t.Fatalf("expected student: %s", otherMe.raw)
	}
	if err := application.CreateAdmin(ctx, "user@example.com", "irrelevant-password", "User"); err != nil {
		t.Fatalf("CreateAdmin existing: %v", err)
	}
	otherMe = other.get("/api/v1/auth/me")
	if otherMe.data["role"] != "owner" {
		t.Fatalf("expected promoted owner: %s", otherMe.raw)
	}
}

func TestPluginHTTPActionsAndEvents(t *testing.T) {
	server, _ := newTestServerWithPlugins(t, "study-tips", "course-journal")
	anon := newTestClient(t, server.URL)

	unauth := anon.get("/api/v1/plugins")
	expectStatus(t, unauth, http.StatusUnauthorized)

	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	me := alice.get("/api/v1/auth/me")
	expectStatus(t, me, http.StatusOK)
	aliceID, _ := me.data["user"].(map[string]any)["id"].(string)
	if aliceID == "" {
		t.Fatalf("missing user id: %s", me.raw)
	}

	list := alice.get("/api/v1/plugins")
	expectStatus(t, list, http.StatusOK)
	plugins, _ := list.data["plugins"].([]any)
	if len(plugins) != 2 {
		t.Fatalf("expected 2 plugins, got %s", list.raw)
	}
	statuses := map[string]string{}
	for _, item := range plugins {
		obj := item.(map[string]any)
		statuses[obj["id"].(string)] = obj["status"].(string)
	}
	if statuses["study-tips"] != "loaded" || statuses["course-journal"] != "loaded" {
		t.Fatalf("unexpected plugin statuses: %+v", statuses)
	}

	tip := alice.get("/api/v1/plugins/study-tips/actions/tip?lang=fr")
	expectStatus(t, tip, http.StatusOK)
	if tip.data["plugin"] != "study-tips" || tip.data["locale"] != "fr" || tip.data["text"] == "" {
		t.Fatalf("unexpected tip response: %s", tip.raw)
	}
	tipPost := alice.post("/api/v1/plugins/study-tips/actions/tip", map[string]any{"anything": true})
	expectStatus(t, tipPost, http.StatusOK)

	missingPlugin := alice.get("/api/v1/plugins/nope/actions/tip")
	expectStatus(t, missingPlugin, http.StatusNotFound)
	if code := errorCode(t, missingPlugin); code != "plugin.not_found" {
		t.Fatalf("unexpected missing plugin code: %q", code)
	}
	missingAction := alice.get("/api/v1/plugins/study-tips/actions/nope")
	expectStatus(t, missingAction, http.StatusNotFound)
	if code := errorCode(t, missingAction); code != "plugin.action_not_found" {
		t.Fatalf("unexpected missing action code: %q", code)
	}

	// Registration already emitted user.registered and the event plugin persisted it.
	summary := alice.get("/api/v1/plugins/course-journal/actions/summary")
	expectStatus(t, summary, http.StatusOK)
	if summary.data["count"] != float64(1) {
		t.Fatalf("expected user.registered event: %s", summary.raw)
	}

	created := alice.post("/api/v1/courses", map[string]any{"title": "Math", "summary": "Algebra"})
	expectStatus(t, created, http.StatusCreated)
	courseID, _ := created.data["id"].(string)

	summary = alice.get("/api/v1/plugins/course-journal/actions/summary")
	expectStatus(t, summary, http.StatusOK)
	if summary.data["count"] != float64(2) {
		t.Fatalf("expected course.created event: %s", summary.raw)
	}
	entries, _ := summary.data["entries"].([]any)
	last := entries[len(entries)-1].(map[string]any)
	if last["event"] != "course.created" || last["target_id"] != courseID {
		t.Fatalf("unexpected last journal entry: %+v", last)
	}
	data, _ := last["data"].(map[string]any)
	if data["title"] != "Math" {
		t.Fatalf("event metadata missing: %+v", last)
	}
}

func TestPluginSettingsAdminAndReloadFlow(t *testing.T) {
	server, application := newTestServerWithPlugins(t, "study-tips")
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)

	settings := alice.get("/api/v1/admin/plugins/study-tips/settings")
	expectStatus(t, settings, http.StatusOK)
	if settings.data["plugin_id"] != "study-tips" {
		t.Fatalf("unexpected settings response: %s", settings.raw)
	}
	schema, _ := settings.data["schema"].([]any)
	if len(schema) != 1 {
		t.Fatalf("unexpected settings schema: %s", settings.raw)
	}
	values, _ := settings.data["values"].(map[string]any)
	if values["default_locale"] != "en" {
		t.Fatalf("unexpected default settings: %s", settings.raw)
	}
	if resp := bob.get("/api/v1/admin/plugins/study-tips/settings"); resp.status != http.StatusForbidden {
		t.Fatalf("student settings status = %d", resp.status)
	}
	anon := newTestClient(t, server.URL)
	if resp := anon.get("/api/v1/admin/plugins/study-tips/settings"); resp.status != http.StatusUnauthorized {
		t.Fatalf("anonymous settings status = %d", resp.status)
	}

	updated := alice.put("/api/v1/admin/plugins/study-tips/settings", map[string]any{
		"values": map[string]any{"default_locale": "fr"},
	})
	expectStatus(t, updated, http.StatusOK)
	values, _ = updated.data["values"].(map[string]any)
	if values["default_locale"] != "fr" {
		t.Fatalf("settings not updated: %s", updated.raw)
	}
	tip := bob.get("/api/v1/plugins/study-tips/actions/tip")
	expectStatus(t, tip, http.StatusOK)
	if tip.data["locale"] != "fr" {
		t.Fatalf("plugin did not use updated settings: %s", tip.raw)
	}

	invalid := alice.put("/api/v1/admin/plugins/study-tips/settings", map[string]any{
		"values": map[string]any{"default_locale": "de", "unknown": 1},
	})
	expectStatus(t, invalid, http.StatusBadRequest)
	if code := errorCode(t, invalid); code != "validation_error" {
		t.Fatalf("unexpected validation code: %q", code)
	}
	fields := errorFields(t, invalid)
	if fields["default_locale"] == nil || fields["unknown"] == nil {
		t.Fatalf("missing validation fields: %s", invalid.raw)
	}
	if resp := alice.put("/api/v1/admin/plugins/missing/settings", map[string]any{"values": map[string]any{}}); resp.status != http.StatusNotFound {
		t.Fatalf("missing plugin settings status = %d", resp.status)
	}
	if resp := bob.post("/api/v1/admin/plugins/reload", nil); resp.status != http.StatusForbidden {
		t.Fatalf("student reload status = %d", resp.status)
	}

	// Reset to manifest defaults.
	reset := alice.put("/api/v1/admin/plugins/study-tips/settings", map[string]any{"values": map[string]any{}})
	expectStatus(t, reset, http.StatusOK)
	values, _ = reset.data["values"].(map[string]any)
	if values["default_locale"] != "en" {
		t.Fatalf("settings not reset: %s", reset.raw)
	}
	if tip := bob.get("/api/v1/plugins/study-tips/actions/tip"); tip.data["locale"] != "en" {
		t.Fatalf("plugin did not revert to defaults: %s", tip.raw)
	}

	// Add a plugin and reload without restarting the server.
	copyDir(t, filepath.Join("..", "..", "examples", "plugins", "course-journal"),
		filepath.Join(application.cfg.PluginsDir, "course-journal"))
	reload := alice.post("/api/v1/admin/plugins/reload", nil)
	expectStatus(t, reload, http.StatusOK)
	plugins, _ := reload.data["plugins"].([]any)
	if len(plugins) != 2 {
		t.Fatalf("expected 2 plugins after reload: %s", reload.raw)
	}
	summary := alice.get("/api/v1/plugins/course-journal/actions/summary")
	expectStatus(t, summary, http.StatusOK)
}

func TestPluginHTTPCapability(t *testing.T) {
	server, _ := newTestServerWithPlugins(t, "http-client")
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)

	list := alice.get("/api/v1/plugins")
	expectStatus(t, list, http.StatusOK)
	plugins, _ := list.data["plugins"].([]any)
	if len(plugins) != 1 {
		t.Fatalf("expected http-client plugin: %s", list.raw)
	}
	info := plugins[0].(map[string]any)
	if info["id"] != "http-client" || info["status"] != "loaded" {
		t.Fatalf("unexpected plugin info: %s", list.raw)
	}
	allowlist, _ := info["http_allowlist"].([]any)
	if len(allowlist) != 2 {
		t.Fatalf("missing http_allowlist: %s", list.raw)
	}

	denied := alice.get("/api/v1/plugins/http-client/actions/fetch?url=https://example.com/data")
	expectStatus(t, denied, http.StatusBadGateway)
	if code := errorCode(t, denied); code != "plugin.execution_failed" {
		t.Fatalf("unexpected error code: %q", code)
	}
}

func TestPluginSignaturePolicyAppWiring(t *testing.T) {
	server, _ := newTestServerWithConfig(t, nil, func(cfg *config.Config) {
		cfg.PluginTrustedKeys = "publisher=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		cfg.PluginSignaturePolicy = "require"
	}, "study-tips")
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)

	list := alice.get("/api/v1/plugins")
	expectStatus(t, list, http.StatusOK)
	plugins, _ := list.data["plugins"].([]any)
	if len(plugins) != 1 {
		t.Fatalf("expected one plugin entry: %s", list.raw)
	}
	info := plugins[0].(map[string]any)
	signature, _ := info["signature"].(map[string]any)
	if info["status"] != "invalid" || signature["state"] != "unsigned" {
		t.Fatalf("expected unsigned plugin to be invalid under require policy: %s", list.raw)
	}
	errorText, _ := info["error"].(string)
	if !strings.Contains(errorText, "not signed") {
		t.Fatalf("unexpected signature error: %q", errorText)
	}
}

func TestPluginWidgetsFlow(t *testing.T) {
	server, _ := newTestServerWithPlugins(t, "widget-demo")
	anon := newTestClient(t, server.URL)
	unauth := anon.get("/api/v1/widgets/dashboard")
	expectStatus(t, unauth, http.StatusUnauthorized)

	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	charlie := newTestClient(t, server.URL)
	regCharlie := charlie.post("/api/v1/auth/register", map[string]any{
		"email": "charlie@example.com", "password": "password123", "display_name": "Charlie",
	})
	expectStatus(t, regCharlie, http.StatusCreated)
	charlie.setCSRF(regCharlie)

	course := alice.post("/api/v1/courses", map[string]any{"title": "Widget Course"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)

	dashboard := bob.get("/api/v1/widgets/dashboard")
	expectStatus(t, dashboard, http.StatusOK)
	widgets, _ := dashboard.data["widgets"].([]any)
	if len(widgets) != 1 {
		t.Fatalf("expected one dashboard widget: %s", dashboard.raw)
	}
	widget := widgets[0].(map[string]any)
	if widget["plugin_id"] != "widget-demo" || widget["widget_id"] != "study-summary" ||
		widget["slot"] != "dashboard" {
		t.Fatalf("unexpected dashboard widget: %s", dashboard.raw)
	}
	elements, _ := widget["elements"].([]any)
	if len(elements) != 4 || !strings.Contains(elements[0].(map[string]any)["text"].(string), "Short focused") {
		t.Fatalf("unexpected widget elements: %s", dashboard.raw)
	}

	courseWidgets := bob.get("/api/v1/courses/" + courseID + "/widgets")
	expectStatus(t, courseWidgets, http.StatusOK)
	items, _ := courseWidgets.data["widgets"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected one course widget: %s", courseWidgets.raw)
	}
	cw := items[0].(map[string]any)
	cwElements, _ := cw["elements"].([]any)
	if cw["widget_id"] != "course-context" || len(cwElements) != 4 ||
		cwElements[1].(map[string]any)["value"] != "Widget Course" {
		t.Fatalf("unexpected course widget: %s", courseWidgets.raw)
	}
	expectStatus(t, charlie.get("/api/v1/courses/"+courseID+"/widgets"), http.StatusForbidden)

	adminWidgets := alice.get("/api/v1/widgets/admin")
	expectStatus(t, adminWidgets, http.StatusOK)
	adminItems, _ := adminWidgets.data["widgets"].([]any)
	if len(adminItems) != 1 {
		t.Fatalf("expected one admin widget: %s", adminWidgets.raw)
	}
	adminWidget := adminItems[0].(map[string]any)
	if adminWidget["widget_id"] != "admin-overview" || adminWidget["slot"] != "admin" {
		t.Fatalf("unexpected admin widget: %s", adminWidgets.raw)
	}
	expectStatus(t, bob.get("/api/v1/widgets/admin"), http.StatusForbidden)
	expectStatus(t, anon.get("/api/v1/widgets/admin"), http.StatusUnauthorized)
	expectStatus(t, bob.get("/api/v1/plugins/widget-demo/actions/admin"), http.StatusForbidden)
	adminAction := alice.get("/api/v1/plugins/widget-demo/actions/admin")
	expectStatus(t, adminAction, http.StatusOK)
	if adminAction.data["title"] != "Admin overview" {
		t.Fatalf("unexpected owner admin action: %s", adminAction.raw)
	}
	expectStatus(t, bob.get("/api/v1/plugins/widget-demo/actions/dashboard"), http.StatusOK)

	missing := alice.get("/api/v1/courses/missing-course/widgets")
	expectStatus(t, missing, http.StatusNotFound)
	if code := errorCode(t, missing); code != "course_not_found" {
		t.Fatalf("unexpected missing course code: %q", code)
	}
}

func TestGlobalSearchFlow(t *testing.T) {
	server, _ := newTestServer(t)
	anon := newTestClient(t, server.URL)
	expectStatus(t, anon.get("/api/v1/search?q=graph"), http.StatusUnauthorized)

	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	meBob := bob.get("/api/v1/auth/me")
	bobID, _ := meBob.data["user"].(map[string]any)["id"].(string)
	charlie := newTestClient(t, server.URL)
	regCharlie := charlie.post("/api/v1/auth/register", map[string]any{
		"email": "charlie@example.com", "password": "password123", "display_name": "Charlie",
	})
	expectStatus(t, regCharlie, http.StatusCreated)
	charlie.setCSRF(regCharlie)

	course := alice.post("/api/v1/courses", map[string]any{
		"title": "Algorithms", "summary": "Sorting and graphs",
	})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)
	detail := alice.get("/api/v1/courses/" + courseID)
	expectStatus(t, detail, http.StatusOK)
	sections, _ := detail.data["sections"].([]any)
	sectionID := sections[0].(map[string]any)["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/resources", map[string]any{
		"section_id": sectionID, "type": "page", "title": "Graph notes", "content": "Euler paths and BFS",
	}), http.StatusCreated)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/announcements", map[string]any{
		"title": "Graph homework", "body": "Read BFS and DFS before class",
	}), http.StatusCreated)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{
		"title": "Graph traversal", "description": "Implement breadth-first search", "max_score": 20,
	}), http.StatusCreated)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{
		"title": "Graph quiz", "description": "Shortest path questions",
	}), http.StatusCreated)
	forum := alice.post("/api/v1/courses/"+courseID+"/forums", map[string]any{
		"title": "Algorithms forum", "description": "",
	})
	expectStatus(t, forum, http.StatusCreated)
	forumID, _ := forum.data["id"].(string)
	expectStatus(t, alice.post("/api/v1/forums/"+forumID+"/discussions", map[string]any{
		"title": "Graph theory", "body": "Share graph resources",
	}), http.StatusCreated)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/calendar/events", map[string]any{
		"title": "Graph review", "description": "Review graph algorithms",
		"starts_at": "2026-12-28T10:00:00Z",
	}), http.StatusCreated)
	var fileBuf bytes.Buffer
	fileForm := multipart.NewWriter(&fileBuf)
	filePart, err := fileForm.CreateFormFile("file", "graph-handout.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = filePart.Write([]byte("graph handout contents"))
	_ = fileForm.WriteField("title", "Graph handout")
	_ = fileForm.WriteField("description", "Printable graph exercises")
	if err := fileForm.Close(); err != nil {
		t.Fatal(err)
	}
	fileReq, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/courses/"+courseID+"/files", &fileBuf)
	if err != nil {
		t.Fatal(err)
	}
	fileReq.Header.Set("Content-Type", fileForm.FormDataContentType())
	fileReq.Header.Set("X-CSRF-Token", alice.csrf)
	fileResp, err := alice.client.Do(fileReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = fileResp.Body.Close()
	if fileResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload course file status = %d", fileResp.StatusCode)
	}

	// Validation and limit handling.
	missing := bob.get("/api/v1/search?q=")
	expectStatus(t, missing, http.StatusBadRequest)
	if fields := errorFields(t, missing); fields["q"] == nil {
		t.Fatalf("missing q field error: %s", missing.raw)
	}
	tooShort := bob.get("/api/v1/search?q=a")
	expectStatus(t, tooShort, http.StatusBadRequest)
	badLimit := bob.get("/api/v1/search?q=graph&limit=0")
	expectStatus(t, badLimit, http.StatusBadRequest)
	if fields := errorFields(t, badLimit); fields["limit"] == nil {
		t.Fatalf("missing limit field error: %s", badLimit.raw)
	}
	tooMany := bob.get("/api/v1/search?q=graph&limit=51")
	expectStatus(t, tooMany, http.StatusBadRequest)
	limited := bob.get("/api/v1/search?q=graph&limit=2")
	expectStatus(t, limited, http.StatusOK)
	if results, _ := limited.data["results"].([]any); len(results) != 2 {
		t.Fatalf("expected 2 limited results: %s", limited.raw)
	}
	empty := bob.get("/api/v1/search?q=zzzznotfound")
	expectStatus(t, empty, http.StatusOK)
	if results, ok := empty.data["results"].([]any); !ok || len(results) != 0 {
		t.Fatalf("expected empty result array: %s", empty.raw)
	}

	// Enrolled student sees every matching accessible type.
	search := bob.get("/api/v1/search?q=graph&limit=50")
	expectStatus(t, search, http.StatusOK)
	if search.data["query"] != "graph" || search.data["count"] == float64(0) {
		t.Fatalf("unexpected search envelope: %s", search.raw)
	}
	results, _ := search.data["results"].([]any)
	types := map[string]int{}
	courseTitles := map[string]string{}
	for _, entry := range results {
		obj := entry.(map[string]any)
		resultType, _ := obj["type"].(string)
		types[resultType]++
		if title, ok := obj["course_title"].(string); ok {
			courseTitles[resultType] = title
		}
		if url, _ := obj["url"].(string); !strings.HasPrefix(url, "/") {
			t.Fatalf("invalid result url: %+v", obj)
		}
	}
	for _, want := range []string{"course", "resource", "announcement", "assignment", "quiz", "discussion", "event", "file"} {
		if types[want] == 0 {
			t.Errorf("missing result type %q: %s", want, search.raw)
		}
		if courseTitles[want] != "Algorithms" {
			t.Errorf("result type %q has course title %q", want, courseTitles[want])
		}
	}

	// Unenrolled student cannot see course content in search.
	hidden := charlie.get("/api/v1/search?q=graph&limit=50")
	expectStatus(t, hidden, http.StatusOK)
	if results, _ := hidden.data["results"].([]any); len(results) != 0 {
		t.Fatalf("unenrolled student saw results: %s", hidden.raw)
	}

	// Group-restricted assignments are hidden from students outside the group.
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "charlie@example.com", "role": "student",
	}), http.StatusCreated)
	group := alice.post("/api/v1/courses/"+courseID+"/groups", map[string]any{
		"name": "Graph group", "description": "",
	})
	expectStatus(t, group, http.StatusCreated)
	groupID, _ := group.data["id"].(string)
	expectStatus(t, alice.put("/api/v1/groups/"+groupID+"/members", map[string]any{
		"user_ids": []string{bobID},
	}), http.StatusOK)
	restricted := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{
		"title": "Secret graph challenge", "description": "Only for the graph group", "max_score": 10,
	})
	expectStatus(t, restricted, http.StatusCreated)
	restrictedID, _ := restricted.data["id"].(string)
	expectStatus(t, alice.put("/api/v1/courses/"+courseID+"/group-restrictions", map[string]any{
		"content_type": "assignment", "content_id": restrictedID, "group_ids": []string{groupID},
	}), http.StatusOK)
	bobSecret := bob.get("/api/v1/search?q=secret%20graph")
	expectStatus(t, bobSecret, http.StatusOK)
	if !strings.Contains(string(bobSecret.raw), `"Secret graph challenge"`) {
		t.Fatalf("group member should see restricted assignment: %s", bobSecret.raw)
	}
	charlieSecret := charlie.get("/api/v1/search?q=secret%20graph")
	expectStatus(t, charlieSecret, http.StatusOK)
	if strings.Contains(string(charlieSecret.raw), `"Secret graph challenge"`) {
		t.Fatalf("non-member should not see restricted assignment: %s", charlieSecret.raw)
	}
}

func TestRemotePluginHTTPFlow(t *testing.T) {
	t.Setenv("ATRIUM_TEST_REMOTE_TOKEN", "remote-secret")
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/invoke" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer remote-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var in struct {
			Kind   string `json:"kind"`
			Action string `json:"action"`
			Locale string `json:"locale"`
			User   struct {
				ID string `json:"id"`
			} `json:"user"`
			Config map[string]any `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if in.Kind == "action" && in.Action == "dashboard" {
			_, _ = w.Write([]byte(`{"kind":"atrium.widget","version":1,"title":"Remote widget","elements":[{"type":"text","text":"Hello from sidecar"}]}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plugin": "remote-demo", "action": in.Action, "locale": in.Locale,
			"user": in.User.ID, "config": in.Config,
		})
	}))
	defer remote.Close()

	pluginsRoot := filepath.Join(t.TempDir(), "plugins")
	pluginDir := filepath.Join(pluginsRoot, "remote-demo")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"remote-demo","name":"Remote Demo","version":"1.0.0","api_version":1,
	  "runtime":"http","endpoint":"` + remote.URL + `/invoke","auth_token_env":"ATRIUM_TEST_REMOTE_TOKEN",
	  "capabilities":["widgets"],
	  "actions":[{"name":"echo"},{"name":"dashboard"}],
	  "widgets":[{"id":"remote-widget","slot":"dashboard","title":"Remote","action":"dashboard"}],
	  "settings":[{"key":"greeting","label":"Greeting","type":"string","default":"hi"}]}`
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	server, _ := newTestServerWithConfig(t, nil, func(cfg *config.Config) {
		cfg.PluginsDir = pluginsRoot
	})
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	aliceID, _ := alice.get("/api/v1/auth/me").data["user"].(map[string]any)["id"].(string)

	list := alice.get("/api/v1/plugins")
	expectStatus(t, list, http.StatusOK)
	plugins, _ := list.data["plugins"].([]any)
	if len(plugins) != 1 {
		t.Fatalf("expected remote plugin: %s", list.raw)
	}
	info := plugins[0].(map[string]any)
	if info["status"] != "loaded" || info["runtime"] != "http" || info["endpoint"] != remote.URL+"/invoke" {
		t.Fatalf("unexpected remote plugin info: %s", list.raw)
	}
	echo := alice.get("/api/v1/plugins/remote-demo/actions/echo")
	expectStatus(t, echo, http.StatusOK)
	configMap, _ := echo.data["config"].(map[string]any)
	if echo.data["user"] != aliceID || configMap["greeting"] != "hi" {
		t.Fatalf("unexpected remote echo: %s", echo.raw)
	}
	widgets := alice.get("/api/v1/widgets/dashboard")
	expectStatus(t, widgets, http.StatusOK)
	items, _ := widgets.data["widgets"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["title"] != "Remote widget" {
		t.Fatalf("unexpected remote widget: %s", widgets.raw)
	}
	update := alice.put("/api/v1/admin/plugins/remote-demo/settings", map[string]any{
		"values": map[string]any{"greeting": "bonjour"},
	})
	expectStatus(t, update, http.StatusOK)
	echo = alice.get("/api/v1/plugins/remote-demo/actions/echo")
	expectStatus(t, echo, http.StatusOK)
	configMap, _ = echo.data["config"].(map[string]any)
	if configMap["greeting"] != "bonjour" {
		t.Fatalf("settings not forwarded to remote plugin: %s", echo.raw)
	}
}

func TestAnnouncementsAndAssignmentsFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "History"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobMe := bob.get("/api/v1/auth/me")
	expectStatus(t, bobMe, http.StatusOK)
	bobID, _ := bobMe.data["user"].(map[string]any)["id"].(string)

	// A user who is not enrolled cannot read announcements or assignments.
	expectStatus(t, bob.get("/api/v1/courses/"+courseID+"/announcements"), http.StatusForbidden)
	expectStatus(t, bob.get("/api/v1/courses/"+courseID+"/assignments"), http.StatusForbidden)
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/announcements", map[string]any{
		"title": "No", "body": "No",
	}), http.StatusForbidden)

	enrol := alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	})
	expectStatus(t, enrol, http.StatusCreated)

	// Announcements.
	ann := alice.post("/api/v1/courses/"+courseID+"/announcements", map[string]any{
		"title": "Welcome", "body": "First class tomorrow",
	})
	expectStatus(t, ann, http.StatusCreated)
	annID, _ := ann.data["id"].(string)
	if annID == "" || ann.data["author_name"] != "Alice" {
		t.Fatalf("unexpected announcement: %s", ann.raw)
	}
	bobAnns := bob.get("/api/v1/courses/" + courseID + "/announcements")
	expectStatus(t, bobAnns, http.StatusOK)
	anns, _ := bobAnns.data["announcements"].([]any)
	if len(anns) != 1 || anns[0].(map[string]any)["title"] != "Welcome" {
		t.Fatalf("unexpected announcements: %s", bobAnns.raw)
	}
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/announcements", map[string]any{
		"title": "No", "body": "No",
	}), http.StatusForbidden)
	expectStatus(t, bob.patch("/api/v1/announcements/"+annID, map[string]any{"title": "No"}), http.StatusForbidden)
	patched := alice.patch("/api/v1/announcements/"+annID, map[string]any{"title": "Welcome!"})
	expectStatus(t, patched, http.StatusOK)
	if patched.data["title"] != "Welcome!" {
		t.Fatalf("unexpected patch: %s", patched.raw)
	}

	// Assignments.
	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{
		"title": "Essay", "description": "Write a page", "due_at": "2026-12-31T12:00:00Z", "max_score": 20,
	})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	if assignmentID == "" || assignment.data["max_score"] != float64(20) {
		t.Fatalf("unexpected assignment: %s", assignment.raw)
	}
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{
		"title": "No", "max_score": 10,
	}), http.StatusForbidden)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/assignments", nil), http.StatusBadRequest)

	bobList := bob.get("/api/v1/courses/" + courseID + "/assignments")
	expectStatus(t, bobList, http.StatusOK)
	items, _ := bobList.data["assignments"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected one assignment: %s", bobList.raw)
	}
	first := items[0].(map[string]any)
	if first["can_manage"] != false || first["title"] != "Essay" {
		t.Fatalf("unexpected student assignment: %+v", first)
	}
	if _, exists := first["my_submission"]; exists {
		t.Fatalf("unexpected submission before submit: %+v", first)
	}

	submit := bob.put("/api/v1/assignments/"+assignmentID+"/submission", map[string]any{"content": "My answer"})
	expectStatus(t, submit, http.StatusOK)
	if submit.data["content"] != "My answer" || submit.data["display_name"] != "Bob" {
		t.Fatalf("unexpected submission: %s", submit.raw)
	}

	bobDetail := bob.get("/api/v1/assignments/" + assignmentID)
	expectStatus(t, bobDetail, http.StatusOK)
	if bobDetail.data["can_manage"] != false {
		t.Fatalf("student should not manage: %s", bobDetail.raw)
	}
	if _, hasSubmissions := bobDetail.data["submissions"]; hasSubmissions {
		t.Fatalf("student must not see all submissions: %s", bobDetail.raw)
	}

	aliceDetail := alice.get("/api/v1/assignments/" + assignmentID)
	expectStatus(t, aliceDetail, http.StatusOK)
	submissions, _ := aliceDetail.data["submissions"].([]any)
	if len(submissions) != 1 {
		t.Fatalf("expected manager to see submission: %s", aliceDetail.raw)
	}
	if submissions[0].(map[string]any)["email"] != "bob@example.com" {
		t.Fatalf("missing student info: %s", aliceDetail.raw)
	}

	expectStatus(t, bob.post("/api/v1/assignments/"+assignmentID+"/submissions/"+bobID+"/grade", map[string]any{
		"grade": 10, "feedback": "Nope",
	}), http.StatusForbidden)
	expectStatus(t, alice.post("/api/v1/assignments/"+assignmentID+"/submissions/"+bobID+"/grade", map[string]any{
		"grade": 25, "feedback": "Too high",
	}), http.StatusBadRequest)
	graded := alice.post("/api/v1/assignments/"+assignmentID+"/submissions/"+bobID+"/grade", map[string]any{
		"grade": 17, "feedback": "Good work",
	})
	expectStatus(t, graded, http.StatusOK)
	if graded.data["grade"] != float64(17) || graded.data["feedback"] != "Good work" {
		t.Fatalf("unexpected grade: %s", graded.raw)
	}

	bobList = bob.get("/api/v1/courses/" + courseID + "/assignments")
	expectStatus(t, bobList, http.StatusOK)
	items, _ = bobList.data["assignments"].([]any)
	mySub, _ := items[0].(map[string]any)["my_submission"].(map[string]any)
	if mySub["grade"] != float64(17) || mySub["feedback"] != "Good work" {
		t.Fatalf("student should see grade: %s", bobList.raw)
	}

	expectStatus(t, bob.delete("/api/v1/assignments/"+assignmentID), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/assignments/"+assignmentID), http.StatusNoContent)
	expectStatus(t, alice.delete("/api/v1/announcements/"+annID), http.StatusNoContent)
	bobAnns = bob.get("/api/v1/courses/" + courseID + "/announcements")
	expectStatus(t, bobAnns, http.StatusOK)
	if anns, _ := bobAnns.data["announcements"].([]any); len(anns) != 0 {
		t.Fatalf("announcements not deleted: %s", bobAnns.raw)
	}

	// Deleting a course cascades its assignments.
	second := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{"title": "Second"})
	expectStatus(t, second, http.StatusCreated)
	secondID, _ := second.data["id"].(string)
	expectStatus(t, alice.delete("/api/v1/courses/"+courseID), http.StatusNoContent)
	expectStatus(t, bob.get("/api/v1/assignments/"+secondID), http.StatusNotFound)

	// Audit trail contains the new actions.
	auditResp := alice.get("/api/v1/audit/events")
	expectStatus(t, auditResp, http.StatusOK)
	events, _ := auditResp.data["events"].([]any)
	seen := map[string]bool{}
	for _, event := range events {
		if action, ok := event.(map[string]any)["action"].(string); ok {
			seen[action] = true
		}
	}
	for _, want := range []string{"announcement.created", "announcement.updated", "announcement.deleted",
		"assignment.created", "submission.submitted", "submission.graded", "assignment.deleted"} {
		if !seen[want] {
			t.Errorf("missing audit action %q", want)
		}
	}
}

func TestQuizzesFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Physics"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	enrol := alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	})
	expectStatus(t, enrol, http.StatusCreated)

	// Question bank is manager-only.
	expectStatus(t, bob.get("/api/v1/courses/"+courseID+"/questions"), http.StatusForbidden)
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/questions", map[string]any{
		"prompt": "No", "options": []map[string]any{{"text": "A", "is_correct": true}, {"text": "B"}},
	}), http.StatusForbidden)
	badQuestion := alice.post("/api/v1/courses/"+courseID+"/questions", map[string]any{
		"prompt": "Bad", "options": []map[string]any{{"text": "A", "is_correct": true}, {"text": "B", "is_correct": true}},
	})
	expectStatus(t, badQuestion, http.StatusBadRequest)

	q1 := alice.post("/api/v1/courses/"+courseID+"/questions", map[string]any{
		"prompt": "Speed of light?", "points": 2, "multiple_answers": false,
		"options": []map[string]any{
			{"text": "300 000 km/s", "is_correct": true},
			{"text": "150 000 km/s", "is_correct": false},
		},
	})
	expectStatus(t, q1, http.StatusCreated)
	q1ID, _ := q1.data["id"].(string)
	q1Options, _ := q1.data["options"].([]any)
	q1CorrectID := q1Options[0].(map[string]any)["id"].(string)
	q1WrongID := q1Options[1].(map[string]any)["id"].(string)
	if q1Options[0].(map[string]any)["is_correct"] != true {
		t.Fatalf("manager should see is_correct: %s", q1.raw)
	}

	q2 := alice.post("/api/v1/courses/"+courseID+"/questions", map[string]any{
		"prompt": "Units of time?", "points": 3, "multiple_answers": true,
		"options": []map[string]any{
			{"text": "Second", "is_correct": true},
			{"text": "Metre", "is_correct": false},
			{"text": "Hour", "is_correct": true},
		},
	})
	expectStatus(t, q2, http.StatusCreated)
	q2ID, _ := q2.data["id"].(string)
	q2Options, _ := q2.data["options"].([]any)
	q2Second := q2Options[0].(map[string]any)["id"].(string)
	q2Metre := q2Options[1].(map[string]any)["id"].(string)
	q2Hour := q2Options[2].(map[string]any)["id"].(string)

	bank := alice.get("/api/v1/courses/" + courseID + "/questions")
	expectStatus(t, bank, http.StatusOK)
	if questions, _ := bank.data["questions"].([]any); len(questions) != 2 {
		t.Fatalf("expected 2 questions: %s", bank.raw)
	}

	// Quiz CRUD and selection.
	quizResp := alice.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{
		"title": "Unit 1 quiz", "description": "Basics", "max_attempts": 2,
	})
	expectStatus(t, quizResp, http.StatusCreated)
	quizID, _ := quizResp.data["id"].(string)
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{"title": "No"}),
		http.StatusForbidden)
	set := alice.put("/api/v1/quizzes/"+quizID+"/questions", map[string]any{
		"question_ids": []string{q2ID, q1ID},
	})
	expectStatus(t, set, http.StatusOK)
	if set.data["question_count"] != float64(2) || set.data["max_score"] != float64(5) {
		t.Fatalf("unexpected quiz detail: %s", set.raw)
	}
	expectStatus(t, bob.put("/api/v1/quizzes/"+quizID+"/questions", map[string]any{
		"question_ids": []string{q1ID},
	}), http.StatusForbidden)

	bobQuiz := bob.get("/api/v1/quizzes/" + quizID)
	expectStatus(t, bobQuiz, http.StatusOK)
	if bobQuiz.data["can_manage"] != false {
		t.Fatalf("student should not manage: %s", bobQuiz.raw)
	}
	bobQuestions, _ := bobQuiz.data["questions"].([]any)
	if len(bobQuestions) != 2 {
		t.Fatalf("unexpected student quiz questions: %s", bobQuiz.raw)
	}
	for _, item := range bobQuestions {
		for _, opt := range item.(map[string]any)["options"].([]any) {
			if _, leaked := opt.(map[string]any)["is_correct"]; leaked {
				t.Fatalf("student must not see correctness: %s", bobQuiz.raw)
			}
		}
	}
	bobQuizzes := bob.get("/api/v1/courses/" + courseID + "/quizzes")
	expectStatus(t, bobQuizzes, http.StatusOK)
	quizList, _ := bobQuizzes.data["quizzes"].([]any)
	if len(quizList) != 1 || quizList[0].(map[string]any)["can_manage"] != false ||
		quizList[0].(map[string]any)["max_score"] != float64(5) {
		t.Fatalf("unexpected student quizzes: %s", bobQuizzes.raw)
	}

	// Attempts and auto-grading.
	expectStatus(t, bob.post("/api/v1/quizzes/"+quizID+"/attempts", map[string]any{
		"answers": map[string]any{"unknown": []string{q1CorrectID}},
	}), http.StatusBadRequest)
	attempt := bob.post("/api/v1/quizzes/"+quizID+"/attempts", map[string]any{
		"answers": map[string]any{
			q1ID: []string{q1CorrectID},
			q2ID: []string{q2Hour, q2Second},
		},
	})
	expectStatus(t, attempt, http.StatusCreated)
	if attempt.data["score"] != float64(5) || attempt.data["max_score"] != float64(5) {
		t.Fatalf("unexpected correct attempt: %s", attempt.raw)
	}
	attemptID, _ := attempt.data["id"].(string)
	answers, _ := attempt.data["answers"].([]any)
	if len(answers) != 2 {
		t.Fatalf("attempt answers missing: %s", attempt.raw)
	}

	second := bob.post("/api/v1/quizzes/"+quizID+"/attempts", map[string]any{
		"answers": map[string]any{
			q1ID: []string{q1WrongID},
			q2ID: []string{q2Second, q2Metre},
		},
	})
	expectStatus(t, second, http.StatusCreated)
	if second.data["score"] != float64(0) {
		t.Fatalf("expected zero score: %s", second.raw)
	}
	exhausted := bob.post("/api/v1/quizzes/"+quizID+"/attempts", map[string]any{})
	expectStatus(t, exhausted, http.StatusConflict)
	if code := errorCode(t, exhausted); code != "quiz.attempts_exhausted" {
		t.Fatalf("unexpected error code %q", code)
	}

	bobAttempts := bob.get("/api/v1/quizzes/" + quizID + "/attempts")
	expectStatus(t, bobAttempts, http.StatusOK)
	if items, _ := bobAttempts.data["attempts"].([]any); len(items) != 2 {
		t.Fatalf("expected 2 own attempts: %s", bobAttempts.raw)
	}
	aliceAttempts := alice.get("/api/v1/quizzes/" + quizID + "/attempts")
	expectStatus(t, aliceAttempts, http.StatusOK)
	allAttempts, _ := aliceAttempts.data["attempts"].([]any)
	if len(allAttempts) != 2 || allAttempts[0].(map[string]any)["email"] != "bob@example.com" {
		t.Fatalf("unexpected manager attempts: %s", aliceAttempts.raw)
	}
	attemptDetail := alice.get("/api/v1/quiz-attempts/" + attemptID)
	expectStatus(t, attemptDetail, http.StatusOK)
	if detailAnswers, _ := attemptDetail.data["answers"].([]any); len(detailAnswers) != 2 {
		t.Fatalf("attempt detail missing answers: %s", attemptDetail.raw)
	}

	// Question removal and cascade.
	inUse := alice.delete("/api/v1/questions/" + q1ID)
	expectStatus(t, inUse, http.StatusConflict)
	if code := errorCode(t, inUse); code != "question.in_use" {
		t.Fatalf("unexpected error code %q", code)
	}
	expectStatus(t, alice.delete("/api/v1/quizzes/"+quizID), http.StatusNoContent)
	expectStatus(t, alice.delete("/api/v1/questions/"+q1ID), http.StatusNoContent)
	expectStatus(t, alice.delete("/api/v1/questions/"+q2ID), http.StatusNoContent)

	auditResp := alice.get("/api/v1/audit/events")
	expectStatus(t, auditResp, http.StatusOK)
	events, _ := auditResp.data["events"].([]any)
	seen := map[string]bool{}
	for _, event := range events {
		if action, ok := event.(map[string]any)["action"].(string); ok {
			seen[action] = true
		}
	}
	for _, want := range []string{
		"question.created", "quiz.created", "quiz.questions.updated",
		"quiz.attempt.submitted", "quiz.deleted", "question.deleted",
	} {
		if !seen[want] {
			t.Errorf("missing audit action %q", want)
		}
	}
}

func testImagePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestImageResourceFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	created := alice.post("/api/v1/courses", map[string]any{"title": "Biology"})
	expectStatus(t, created, http.StatusCreated)
	courseID, _ := created.data["id"].(string)
	sections, _ := created.data["sections"].([]any)
	sectionID, _ := sections[0].(map[string]any)["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)

	imageBytes := testImagePNG(t)
	invalid := alice.upload("/api/v1/courses/"+courseID+"/resources/image", sectionID, "Bad", "bad.txt", []byte("not an image"))
	expectStatus(t, invalid, http.StatusBadRequest)
	if fields := errorFields(t, invalid); fields["file"] == nil {
		t.Fatalf("expected file validation error: %s", invalid.raw)
	}
	forbidden := bob.upload("/api/v1/courses/"+courseID+"/resources/image", sectionID, "Nope", "x.png", imageBytes)
	expectStatus(t, forbidden, http.StatusForbidden)

	uploaded := alice.upload("/api/v1/courses/"+courseID+"/resources/image", sectionID, "Diagram", "diagram.png", imageBytes)
	expectStatus(t, uploaded, http.StatusCreated)
	resourceID, _ := uploaded.data["id"].(string)
	if uploaded.data["type"] != "image" || uploaded.data["mime_type"] != "image/png" ||
		uploaded.data["file_name"] != "diagram.png" || uploaded.data["file_size"] != float64(len(imageBytes)) {
		t.Fatalf("unexpected image resource: %s", uploaded.raw)
	}

	imagePath := "/api/v1/courses/" + courseID + "/resources/" + resourceID + "/image"
	expectStatus(t, bob.get(imagePath), http.StatusForbidden)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)

	courseDetail := bob.get("/api/v1/courses/" + courseID)
	expectStatus(t, courseDetail, http.StatusOK)
	resources, _ := courseDetail.data["resources"].([]any)
	if len(resources) != 1 || resources[0].(map[string]any)["type"] != "image" ||
		resources[0].(map[string]any)["mime_type"] != "image/png" {
		t.Fatalf("image resource missing from course: %s", courseDetail.raw)
	}
	expectStatus(t, bob.get(imagePath+"?size=bogus"), http.StatusBadRequest)
	expectStatus(t, bob.get(imagePath+"?size=thumb"), http.StatusOK)
	imageResp := bob.get(imagePath)
	expectStatus(t, imageResp, http.StatusOK)
	if !bytes.Equal(imageResp.raw, imageBytes) {
		t.Fatalf("image bytes mismatch: got %d want %d", len(imageResp.raw), len(imageBytes))
	}
	if ct := imageResp.data; ct != nil {
		t.Fatal("binary response should not be parsed as JSON")
	}
	// Check content type through a raw request.
	req, err := http.NewRequest(http.MethodGet, server.URL+imagePath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "image/*")
	rawResp, err := bob.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawResp.Body.Close()
	if ct := rawResp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content type = %q", ct)
	}
	if disp := rawResp.Header.Get("Content-Disposition"); !strings.Contains(disp, "diagram.png") {
		t.Fatalf("content disposition = %q", disp)
	}

	expectStatus(t, alice.delete("/api/v1/courses/"+courseID+"/resources/"+resourceID), http.StatusNoContent)
	expectStatus(t, bob.get(imagePath), http.StatusNotFound)

	auditResp := alice.get("/api/v1/audit/events")
	expectStatus(t, auditResp, http.StatusOK)
	events, _ := auditResp.data["events"].([]any)
	seen := map[string]bool{}
	for _, event := range events {
		if action, ok := event.(map[string]any)["action"].(string); ok {
			seen[action] = true
		}
	}
	for _, want := range []string{"resource.created", "resource.deleted"} {
		if !seen[want] {
			t.Errorf("missing audit action %q", want)
		}
	}
}

func TestAdminMembersAndAuditPagination(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobMe := bob.get("/api/v1/auth/me")
	expectStatus(t, bobMe, http.StatusOK)
	bobID, _ := bobMe.data["user"].(map[string]any)["id"].(string)
	aliceMe := alice.get("/api/v1/auth/me")
	expectStatus(t, aliceMe, http.StatusOK)
	aliceID, _ := aliceMe.data["user"].(map[string]any)["id"].(string)

	expectStatus(t, bob.get("/api/v1/admin/members"), http.StatusForbidden)
	expectStatus(t, bob.patch("/api/v1/admin/members/"+aliceID, map[string]any{"role": "student"}), http.StatusForbidden)

	membersResp := alice.get("/api/v1/admin/members")
	expectStatus(t, membersResp, http.StatusOK)
	members, _ := membersResp.data["members"].([]any)
	if len(members) != 2 {
		t.Fatalf("expected 2 members: %s", membersResp.raw)
	}
	byID := map[string]map[string]any{}
	for _, item := range members {
		obj := item.(map[string]any)
		byID[obj["user_id"].(string)] = obj
	}
	if byID[bobID]["email"] != "bob@example.com" || byID[bobID]["display_name"] != "Bob" ||
		byID[bobID]["role"] != "student" {
		t.Fatalf("unexpected member view: %+v", byID[bobID])
	}
	if byID[aliceID]["role"] != "owner" {
		t.Fatalf("unexpected owner view: %+v", byID[aliceID])
	}

	expectStatus(t, alice.patch("/api/v1/admin/members/"+bobID, map[string]any{"role": "admin"}), http.StatusBadRequest)
	expectStatus(t, alice.patch("/api/v1/admin/members/missing", map[string]any{"role": "teacher"}), http.StatusNotFound)
	lastOwner := alice.patch("/api/v1/admin/members/"+aliceID, map[string]any{"role": "student"})
	expectStatus(t, lastOwner, http.StatusConflict)
	if code := errorCode(t, lastOwner); code != "org.last_owner" {
		t.Fatalf("unexpected error code %q", code)
	}
	promoted := alice.patch("/api/v1/admin/members/"+bobID, map[string]any{"role": "teacher"})
	expectStatus(t, promoted, http.StatusOK)
	if promoted.data["role"] != "teacher" || promoted.data["email"] != "bob@example.com" {
		t.Fatalf("unexpected promoted member: %s", promoted.raw)
	}
	bobMe = bob.get("/api/v1/auth/me")
	expectStatus(t, bobMe, http.StatusOK)
	if bobMe.data["role"] != "teacher" {
		t.Fatalf("role change not reflected: %s", bobMe.raw)
	}

	// Audit pagination and new admin event.
	page1 := alice.get("/api/v1/audit/events?limit=2&offset=0")
	expectStatus(t, page1, http.StatusOK)
	if page1.data["limit"] != float64(2) || page1.data["offset"] != float64(0) {
		t.Fatalf("unexpected pagination metadata: %s", page1.raw)
	}
	total, _ := page1.data["total"].(float64)
	if total < 2 {
		t.Fatalf("expected audit total >= 2: %s", page1.raw)
	}
	events1, _ := page1.data["events"].([]any)
	if len(events1) != 2 {
		t.Fatalf("expected 2 events: %s", page1.raw)
	}
	page2 := alice.get("/api/v1/audit/events?limit=2&offset=2")
	expectStatus(t, page2, http.StatusOK)
	events2, _ := page2.data["events"].([]any)
	if len(events2) > 0 && events1[0].(map[string]any)["id"] == events2[0].(map[string]any)["id"] {
		t.Fatalf("offset returned duplicate page: %s", page2.raw)
	}
	expectStatus(t, alice.get("/api/v1/audit/events?offset=-1"), http.StatusBadRequest)
	expectStatus(t, alice.get("/api/v1/audit/events?limit=0"), http.StatusBadRequest)

	allEvents := alice.get("/api/v1/audit/events?limit=200")
	expectStatus(t, allEvents, http.StatusOK)
	seen := map[string]bool{}
	for _, item := range allEvents.data["events"].([]any) {
		if action, ok := item.(map[string]any)["action"].(string); ok {
			seen[action] = true
		}
	}
	if !seen["org.member.role_updated"] {
		t.Fatalf("missing admin audit event: %s", allEvents.raw)
	}
}

type testMailer struct {
	messages []mailer.Message
}

func (m *testMailer) Send(_ context.Context, msg mailer.Message) error {
	m.messages = append(m.messages, msg)
	return nil
}

func newTestServerWithMailer(t *testing.T, m mailer.Mailer) (*httptest.Server, *App) {
	t.Helper()
	return newTestServerWithPluginsAndMailer(t, m)
}

func extractToken(t *testing.T, text, marker string) string {
	t.Helper()
	idx := strings.Index(text, marker)
	if idx < 0 {
		t.Fatalf("marker %q not found in email: %s", marker, text)
	}
	rest := text[idx+len(marker):]
	return strings.Fields(rest)[0]
}

func TestInvitationsAndPasswordResetFlow(t *testing.T) {
	mail := &testMailer{}
	server, _ := newTestServerWithMailer(t, mail)

	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)

	// Owner invites a teacher.
	invite := alice.post("/api/v1/admin/invitations", map[string]any{
		"email": "bob@example.com", "role": "teacher",
	})
	expectStatus(t, invite, http.StatusCreated)
	inviteID, _ := invite.data["id"].(string)
	if inviteID == "" || invite.data["email"] != "bob@example.com" || invite.data["role"] != "teacher" {
		t.Fatalf("unexpected invitation: %s", invite.raw)
	}
	if len(mail.messages) != 1 || mail.messages[0].To != "bob@example.com" {
		t.Fatalf("invitation email missing: %+v", mail.messages)
	}
	inviteToken := strings.SplitN(extractToken(t, mail.messages[0].Text, "invite="), "&", 2)[0]

	expectStatus(t, alice.post("/api/v1/admin/invitations", map[string]any{
		"email": "bad", "role": "teacher",
	}), http.StatusBadRequest)

	bob := newTestClient(t, server.URL)
	badInvite := bob.post("/api/v1/auth/register", map[string]any{
		"email": "carol@example.com", "password": "password123", "display_name": "Carol",
		"invite_token": "bogus",
	})
	expectStatus(t, badInvite, http.StatusBadRequest)
	if fields := errorFields(t, badInvite); fields["invite_token"] == nil {
		t.Fatalf("expected invite_token validation error: %s", badInvite.raw)
	}

	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
		"invite_token": inviteToken,
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobMe := bob.get("/api/v1/auth/me")
	expectStatus(t, bobMe, http.StatusOK)
	if bobMe.data["role"] != "teacher" {
		t.Fatalf("invited teacher role not applied: %s", bobMe.raw)
	}

	invList := alice.get("/api/v1/admin/invitations")
	expectStatus(t, invList, http.StatusOK)
	invs, _ := invList.data["invitations"].([]any)
	if len(invs) != 1 || invs[0].(map[string]any)["accepted_at"] == nil || invs[0].(map[string]any)["accepted_at"] == "" {
		t.Fatalf("invitation not marked accepted: %s", invList.raw)
	}

	// Revoked invitation cannot be used.
	revokeInvite := alice.post("/api/v1/admin/invitations", map[string]any{
		"email": "dave@example.com", "role": "student",
	})
	expectStatus(t, revokeInvite, http.StatusCreated)
	revokeID, _ := revokeInvite.data["id"].(string)
	revokeToken := strings.SplitN(extractToken(t, mail.messages[len(mail.messages)-1].Text, "invite="), "&", 2)[0]
	expectStatus(t, alice.delete("/api/v1/admin/invitations/"+revokeID), http.StatusNoContent)
	dave := newTestClient(t, server.URL)
	revokedAttempt := dave.post("/api/v1/auth/register", map[string]any{
		"email": "dave@example.com", "password": "password123", "display_name": "Dave",
		"invite_token": revokeToken,
	})
	expectStatus(t, revokedAttempt, http.StatusBadRequest)

	// Password reset.
	forgot := alice.post("/api/v1/auth/password/forgot", map[string]any{"email": "alice@example.com"})
	expectStatus(t, forgot, http.StatusNoContent)
	lastMail := mail.messages[len(mail.messages)-1]
	if lastMail.To != "alice@example.com" || !strings.Contains(lastMail.Subject, "Reset") {
		t.Fatalf("unexpected reset email: %+v", lastMail)
	}
	resetToken := extractToken(t, lastMail.Text, "token=")
	daveCount := len(mail.messages)
	expectStatus(t, dave.post("/api/v1/auth/password/forgot", map[string]any{"email": "nobody@example.com"}), http.StatusNoContent)
	if len(mail.messages) != daveCount {
		t.Fatal("unknown email must not send a reset email")
	}
	invalidReset := dave.post("/api/v1/auth/password/reset", map[string]any{
		"token": "wrong", "password": "newpassword123",
	})
	expectStatus(t, invalidReset, http.StatusBadRequest)
	if fields := errorFields(t, invalidReset); fields["token"] == nil {
		t.Fatalf("expected token validation error: %s", invalidReset.raw)
	}
	expectStatus(t, alice.post("/api/v1/auth/password/reset", map[string]any{
		"token": resetToken, "password": "newpassword123",
	}), http.StatusNoContent)
	// Existing session is revoked by password reset.
	expectStatus(t, alice.get("/api/v1/auth/me"), http.StatusUnauthorized)
	oldLogin := alice.post("/api/v1/auth/login", map[string]any{
		"email": "alice@example.com", "password": "password123",
	})
	expectStatus(t, oldLogin, http.StatusUnauthorized)
	newLogin := alice.post("/api/v1/auth/login", map[string]any{
		"email": "alice@example.com", "password": "newpassword123",
	})
	expectStatus(t, newLogin, http.StatusOK)

	auditResp := bob.get("/api/v1/audit/events")
	expectStatus(t, auditResp, http.StatusForbidden)
}

func TestGradebookAndSubmissionFilesFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Physics"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobMe := bob.get("/api/v1/auth/me")
	bobID, _ := bobMe.data["user"].(map[string]any)["id"].(string)

	carol := newTestClient(t, server.URL)
	regCarol := carol.post("/api/v1/auth/register", map[string]any{
		"email": "carol@example.com", "password": "password123", "display_name": "Carol",
	})
	expectStatus(t, regCarol, http.StatusCreated)
	carol.setCSRF(regCarol)
	carolMe := carol.get("/api/v1/auth/me")
	carolID, _ := carolMe.data["user"].(map[string]any)["id"].(string)

	for _, email := range []string{"bob@example.com", "carol@example.com"} {
		expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
			"email": email, "role": "student",
		}), http.StatusCreated)
	}

	// Assignment with a file submission.
	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{
		"title": "Lab report", "max_score": 20,
	})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	badUpload := bob.uploadFile("/api/v1/assignments/"+assignmentID+"/submission/files", "virus.exe", []byte("x"))
	expectStatus(t, badUpload, http.StatusBadRequest)
	fileResp := bob.uploadFile("/api/v1/assignments/"+assignmentID+"/submission/files", "report.pdf", []byte("%PDF-1.4 test"))
	expectStatus(t, fileResp, http.StatusCreated)
	fileID, _ := fileResp.data["id"].(string)
	if fileResp.data["file_name"] != "report.pdf" || fileResp.data["file_size"] != float64(13) {
		t.Fatalf("unexpected file metadata: %s", fileResp.raw)
	}
	downloadPath := "/api/v1/assignments/" + assignmentID + "/submission/files/" + fileID
	expectStatus(t, carol.get(downloadPath), http.StatusForbidden)
	download := bob.get(downloadPath)
	expectStatus(t, download, http.StatusOK)
	if string(download.raw) != "%PDF-1.4 test" {
		t.Fatalf("unexpected download: %q", download.raw)
	}
	managerDownload := alice.get(downloadPath)
	expectStatus(t, managerDownload, http.StatusOK)

	expectStatus(t, alice.post("/api/v1/assignments/"+assignmentID+"/submissions/"+bobID+"/grade", map[string]any{
		"grade": 15, "feedback": "Good",
	}), http.StatusOK)

	// Quiz attempt.
	question := alice.post("/api/v1/courses/"+courseID+"/questions", map[string]any{
		"prompt": "Unit of force?", "points": 5,
		"options": []map[string]any{
			{"text": "Newton", "is_correct": true},
			{"text": "Watt", "is_correct": false},
		},
	})
	expectStatus(t, question, http.StatusCreated)
	questionID, _ := question.data["id"].(string)
	qOptions, _ := question.data["options"].([]any)
	correctOptionID, _ := qOptions[0].(map[string]any)["id"].(string)
	quiz := alice.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{
		"title": "Quiz 1", "max_attempts": 2,
	})
	expectStatus(t, quiz, http.StatusCreated)
	quizID, _ := quiz.data["id"].(string)
	expectStatus(t, alice.put("/api/v1/quizzes/"+quizID+"/questions", map[string]any{
		"question_ids": []string{questionID},
	}), http.StatusOK)
	attempt := bob.post("/api/v1/quizzes/"+quizID+"/attempts", map[string]any{
		"answers": map[string]any{questionID: []string{correctOptionID}},
	})
	expectStatus(t, attempt, http.StatusCreated)

	// Manual grade item.
	manual := alice.post("/api/v1/courses/"+courseID+"/gradebook/items", map[string]any{
		"title": "Participation", "max_score": 10,
	})
	expectStatus(t, manual, http.StatusCreated)
	manualID, _ := manual.data["manual_id"].(string)
	expectStatus(t, alice.put("/api/v1/gradebook/items/"+manualID+"/grades/"+bobID, map[string]any{
		"grade": 8, "feedback": "Active",
	}), http.StatusOK)
	expectStatus(t, alice.put("/api/v1/gradebook/items/"+manualID+"/grades/"+bobID, map[string]any{
		"grade": 11,
	}), http.StatusBadRequest)
	expectStatus(t, alice.put("/api/v1/gradebook/items/"+manualID+"/grades/missing", map[string]any{
		"grade": 5,
	}), http.StatusNotFound)

	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/gradebook/items", map[string]any{
		"title": "No", "max_score": 10,
	}), http.StatusForbidden)
	expectStatus(t, bob.put("/api/v1/gradebook/items/"+manualID+"/grades/"+bobID, map[string]any{
		"grade": 10,
	}), http.StatusForbidden)

	book := alice.get("/api/v1/courses/" + courseID + "/gradebook")
	expectStatus(t, book, http.StatusOK)
	if book.data["can_manage"] != true {
		t.Fatalf("manager flag missing: %s", book.raw)
	}
	items, _ := book.data["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("expected 3 grade items: %s", book.raw)
	}
	rows, _ := book.data["rows"].([]any)
	if len(rows) != 2 {
		t.Fatalf("expected 2 student rows: %s", book.raw)
	}
	rowsByID := map[string]map[string]any{}
	for _, row := range rows {
		obj := row.(map[string]any)
		rowsByID[obj["user_id"].(string)] = obj
	}
	bobRow := rowsByID[bobID]
	scores, _ := bobRow["scores"].(map[string]any)
	if scores["manual:"+manualID] != float64(8) || scores["assignment:"+assignmentID] != float64(15) ||
		scores["quiz:"+quizID] != float64(5) {
		t.Fatalf("unexpected bob scores: %+v", bobRow)
	}
	if bobRow["total_earned"] != float64(28) || bobRow["total_max"] != float64(35) {
		t.Fatalf("unexpected bob totals: %+v", bobRow)
	}
	carolRow := rowsByID[carolID]
	if scores, _ := carolRow["scores"].(map[string]any); len(scores) != 0 {
		t.Fatalf("carol should have no scores: %+v", carolRow)
	}

	studentBook := bob.get("/api/v1/courses/" + courseID + "/gradebook")
	expectStatus(t, studentBook, http.StatusOK)
	if studentBook.data["can_manage"] != false {
		t.Fatalf("student should not manage gradebook: %s", studentBook.raw)
	}
	studentRows, _ := studentBook.data["rows"].([]any)
	if len(studentRows) != 1 || studentRows[0].(map[string]any)["user_id"] != bobID {
		t.Fatalf("student should see own row only: %s", studentBook.raw)
	}

	expectStatus(t, bob.delete("/api/v1/gradebook/items/"+manualID), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/gradebook/items/"+manualID), http.StatusNoContent)

	auditResp := alice.get("/api/v1/audit/events?limit=200")
	expectStatus(t, auditResp, http.StatusOK)
	seen := map[string]bool{}
	for _, event := range auditResp.data["events"].([]any) {
		if action, ok := event.(map[string]any)["action"].(string); ok {
			seen[action] = true
		}
	}
	for _, want := range []string{
		"submission.file.uploaded", "gradebook.item.created", "gradebook.grade.updated", "gradebook.item.deleted",
	} {
		if !seen[want] {
			t.Errorf("missing audit action %q", want)
		}
	}
}

func TestCohortsGroupsAndCohortEnrolmentFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "History"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	students := map[string]string{}
	for _, name := range []string{"bob", "carol"} {
		client := newTestClient(t, server.URL)
		resp := client.post("/api/v1/auth/register", map[string]any{
			"email": name + "@example.com", "password": "password123", "display_name": name,
		})
		expectStatus(t, resp, http.StatusCreated)
		client.setCSRF(resp)
		me := client.get("/api/v1/auth/me")
		expectStatus(t, me, http.StatusOK)
		userID, _ := me.data["user"].(map[string]any)["id"].(string)
		students[name] = userID
		if name == "bob" {
			expectStatus(t, client.post("/api/v1/cohorts", map[string]any{"name": "No"}), http.StatusForbidden)
			expectStatus(t, client.get("/api/v1/cohorts"), http.StatusForbidden)
		}
	}

	cohort := alice.post("/api/v1/cohorts", map[string]any{"name": "2026", "description": "First year"})
	expectStatus(t, cohort, http.StatusCreated)
	cohortID, _ := cohort.data["id"].(string)
	expectStatus(t, alice.post("/api/v1/cohorts", map[string]any{"name": " "}), http.StatusBadRequest)
	members := alice.put("/api/v1/cohorts/"+cohortID+"/members", map[string]any{
		"user_ids": []string{students["bob"], students["carol"]},
	})
	expectStatus(t, members, http.StatusOK)
	if members.data["member_count"] != float64(2) {
		t.Fatalf("unexpected cohort members: %s", members.raw)
	}
	cohorts := alice.get("/api/v1/cohorts")
	expectStatus(t, cohorts, http.StatusOK)
	if list, _ := cohorts.data["cohorts"].([]any); len(list) != 1 {
		t.Fatalf("unexpected cohorts list: %s", cohorts.raw)
	}

	// Bulk cohort enrolment is idempotent.
	enrol := alice.post("/api/v1/courses/"+courseID+"/enrolments/cohort", map[string]any{
		"cohort_id": cohortID, "role": "student",
	})
	expectStatus(t, enrol, http.StatusOK)
	if enrol.data["total"] != float64(2) || enrol.data["enrolled"] != float64(2) {
		t.Fatalf("unexpected cohort enrolment: %s", enrol.raw)
	}
	again := alice.post("/api/v1/courses/"+courseID+"/enrolments/cohort", map[string]any{
		"cohort_id": cohortID, "role": "student",
	})
	expectStatus(t, again, http.StatusOK)
	if again.data["skipped"] != float64(2) {
		t.Fatalf("second cohort enrolment should skip: %s", again.raw)
	}
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments/cohort", map[string]any{
		"cohort_id": "missing", "role": "student",
	}), http.StatusNotFound)

	bob := newTestClient(t, server.URL)
	login := bob.post("/api/v1/auth/login", map[string]any{"email": "bob@example.com", "password": "password123"})
	expectStatus(t, login, http.StatusOK)
	bob.setCSRF(login)
	bobCourses := bob.get("/api/v1/courses")
	expectStatus(t, bobCourses, http.StatusOK)
	if list, _ := bobCourses.data["courses"].([]any); len(list) != 1 || list[0].(map[string]any)["id"] != courseID {
		t.Fatalf("cohort enrolment not visible to student: %s", bobCourses.raw)
	}

	// Course groups.
	group := alice.post("/api/v1/courses/"+courseID+"/groups", map[string]any{"name": "Group A"})
	expectStatus(t, group, http.StatusCreated)
	groupID, _ := group.data["id"].(string)
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/groups", map[string]any{"name": "No"}), http.StatusForbidden)
	badMembers := alice.put("/api/v1/groups/"+groupID+"/members", map[string]any{
		"user_ids": []string{students["bob"], "missing"},
	})
	expectStatus(t, badMembers, http.StatusBadRequest)
	groupMembers := alice.put("/api/v1/groups/"+groupID+"/members", map[string]any{
		"user_ids": []string{students["bob"]},
	})
	expectStatus(t, groupMembers, http.StatusOK)
	if groupMembers.data["member_count"] != float64(1) {
		t.Fatalf("unexpected group members: %s", groupMembers.raw)
	}
	aliceID, _ := alice.get("/api/v1/auth/me").data["user"].(map[string]any)["id"].(string)
	expectStatus(t, alice.put("/api/v1/groups/"+groupID+"/members", map[string]any{
		"user_ids": []string{aliceID},
	}), http.StatusBadRequest)
	groupsResp := alice.get("/api/v1/courses/" + courseID + "/groups")
	expectStatus(t, groupsResp, http.StatusOK)
	if list, _ := groupsResp.data["groups"].([]any); len(list) != 1 {
		t.Fatalf("unexpected groups: %s", groupsResp.raw)
	}
	expectStatus(t, bob.get("/api/v1/courses/"+courseID+"/groups"), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/groups/"+groupID), http.StatusNoContent)
	expectStatus(t, alice.delete("/api/v1/cohorts/"+cohortID), http.StatusNoContent)

	auditResp := alice.get("/api/v1/audit/events?limit=200")
	expectStatus(t, auditResp, http.StatusOK)
	seen := map[string]bool{}
	for _, event := range auditResp.data["events"].([]any) {
		if action, ok := event.(map[string]any)["action"].(string); ok {
			seen[action] = true
		}
	}
	for _, want := range []string{
		"cohort.created", "cohort.members.updated", "enrolment.cohort.applied",
		"group.created", "group.members.updated", "group.deleted", "cohort.deleted",
	} {
		if !seen[want] {
			t.Errorf("missing audit action %q", want)
		}
	}
}

func TestForumsAndCalendarFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Literature"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)
	bobMe := bob.get("/api/v1/auth/me")
	bobID, _ := bobMe.data["user"].(map[string]any)["id"].(string)

	// Forums.
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/forums", map[string]any{"title": "No"}), http.StatusForbidden)
	forum := alice.post("/api/v1/courses/"+courseID+"/forums", map[string]any{
		"title": "General", "description": "Course news",
	})
	expectStatus(t, forum, http.StatusCreated)
	forumID, _ := forum.data["id"].(string)
	disc := bob.post("/api/v1/forums/"+forumID+"/discussions", map[string]any{
		"title": "First question", "body": "Any tips?",
	})
	expectStatus(t, disc, http.StatusCreated)
	discID, _ := disc.data["id"].(string)
	post := alice.post("/api/v1/discussions/"+discID+"/posts", map[string]any{"body": "Read chapter 1."})
	expectStatus(t, post, http.StatusCreated)
	postID, _ := post.data["id"].(string)
	forumDetail := bob.get("/api/v1/forums/" + forumID)
	expectStatus(t, forumDetail, http.StatusOK)
	if list, _ := forumDetail.data["discussions"].([]any); len(list) != 1 || list[0].(map[string]any)["author_name"] != "Bob" {
		t.Fatalf("unexpected forum detail: %s", forumDetail.raw)
	}
	discDetail := bob.get("/api/v1/discussions/" + discID)
	expectStatus(t, discDetail, http.StatusOK)
	if posts, _ := discDetail.data["posts"].([]any); len(posts) != 1 || posts[0].(map[string]any)["author_name"] != "Alice" {
		t.Fatalf("unexpected discussion detail: %s", discDetail.raw)
	}
	expectStatus(t, bob.delete("/api/v1/posts/"+postID), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/posts/"+postID), http.StatusNoContent)
	expectStatus(t, bob.delete("/api/v1/discussions/"+discID), http.StatusNoContent)
	expectStatus(t, bob.get("/api/v1/discussions/"+discID), http.StatusNotFound)
	expectStatus(t, bob.delete("/api/v1/forums/"+forumID), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/forums/"+forumID), http.StatusNoContent)

	// Calendar: manual event + assignment deadline.
	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{
		"title": "Essay", "due_at": "2026-03-10T12:00:00Z", "max_score": 20,
	})
	expectStatus(t, assignment, http.StatusCreated)
	event := alice.post("/api/v1/courses/"+courseID+"/calendar/events", map[string]any{
		"title": "Workshop", "description": "Room 2", "starts_at": "2026-03-05T09:00:00+01:00",
		"ends_at": "2026-03-05T11:00:00+01:00",
	})
	expectStatus(t, event, http.StatusCreated)
	eventID, _ := event.data["id"].(string)
	if event.data["starts_at"] != "2026-03-05T08:00:00Z" {
		t.Fatalf("unexpected normalized event: %s", event.raw)
	}
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/calendar/events", map[string]any{
		"title": "Bad", "starts_at": "not-a-date",
	}), http.StatusBadRequest)
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/calendar/events", map[string]any{
		"title": "No", "starts_at": "2026-03-05T09:00:00Z",
	}), http.StatusForbidden)
	calendarResp := bob.get("/api/v1/courses/" + courseID + "/calendar")
	expectStatus(t, calendarResp, http.StatusOK)
	events, _ := calendarResp.data["events"].([]any)
	if len(events) != 2 {
		t.Fatalf("expected event and assignment deadline: %s", calendarResp.raw)
	}
	if events[0].(map[string]any)["type"] != "event" || events[1].(map[string]any)["type"] != "assignment" ||
		events[1].(map[string]any)["editable"] != false {
		t.Fatalf("unexpected calendar events: %s", calendarResp.raw)
	}
	expectStatus(t, bob.patch("/api/v1/calendar/events/"+eventID, map[string]any{"title": "No"}), http.StatusForbidden)
	patched := alice.patch("/api/v1/calendar/events/"+eventID, map[string]any{"title": "Workshop 2"})
	expectStatus(t, patched, http.StatusOK)
	expectStatus(t, alice.delete("/api/v1/calendar/events/"+eventID), http.StatusNoContent)

	auditResp := alice.get("/api/v1/audit/events?limit=200")
	expectStatus(t, auditResp, http.StatusOK)
	seen := map[string]bool{}
	for _, item := range auditResp.data["events"].([]any) {
		if action, ok := item.(map[string]any)["action"].(string); ok {
			seen[action] = true
		}
	}
	for _, want := range []string{
		"forum.created", "forum.discussion.created", "forum.post.created",
		"forum.post.deleted", "forum.discussion.deleted", "forum.deleted",
		"calendar.event.created", "calendar.event.updated", "calendar.event.deleted",
	} {
		if !seen[want] {
			t.Errorf("missing audit action %q", want)
		}
	}
	_ = bobID
}

func TestMFAFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)

	providers := alice.get("/api/v1/auth/providers")
	expectStatus(t, providers, http.StatusOK)
	if providers.data["oidc_enabled"] != false || providers.data["saml_enabled"] != false {
		t.Fatalf("expected OIDC and SAML disabled: %s", providers.raw)
	}

	status := alice.get("/api/v1/auth/mfa")
	expectStatus(t, status, http.StatusOK)
	if status.data["enabled"] != false {
		t.Fatalf("unexpected MFA status: %s", status.raw)
	}
	setup := alice.post("/api/v1/auth/mfa/setup", map[string]any{})
	expectStatus(t, setup, http.StatusOK)
	secret, _ := setup.data["secret"].(string)
	if secret == "" || !strings.HasPrefix(setup.data["otpauth_url"].(string), "otpauth://") {
		t.Fatalf("unexpected setup response: %s", setup.raw)
	}
	expectStatus(t, alice.post("/api/v1/auth/mfa/enable", map[string]any{"code": "000000"}), http.StatusUnauthorized)
	code, err := totp.Code(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, alice.post("/api/v1/auth/mfa/enable", map[string]any{"code": code}), http.StatusNoContent)
	status = alice.get("/api/v1/auth/mfa")
	expectStatus(t, status, http.StatusOK)
	if status.data["enabled"] != true {
		t.Fatalf("unexpected MFA status: %s", status.raw)
	}

	// Logging in now returns a challenge instead of a session.
	second := newTestClient(t, server.URL)
	login := second.post("/api/v1/auth/login", map[string]any{
		"email": "alice@example.com", "password": "password123",
	})
	expectStatus(t, login, http.StatusOK)
	if login.data["mfa_required"] != true || login.data["challenge_token"] == "" {
		t.Fatalf("expected MFA challenge: %s", login.raw)
	}
	if login.data["user"] != nil {
		t.Fatalf("challenge response must not expose user session: %s", login.raw)
	}
	expectStatus(t, second.get("/api/v1/auth/me"), http.StatusUnauthorized)
	challenge, _ := login.data["challenge_token"].(string)
	verify := second.post("/api/v1/auth/mfa/verify", map[string]any{
		"challenge_token": challenge, "code": "000000",
	})
	expectStatus(t, verify, http.StatusUnauthorized)
	if errorCode(t, verify) != "auth.invalid_mfa_code" {
		t.Fatalf("unexpected error code: %s", verify.raw)
	}
	verify = second.post("/api/v1/auth/mfa/verify", map[string]any{
		"challenge_token": challenge, "code": code,
	})
	expectStatus(t, verify, http.StatusOK)
	second.setCSRF(verify)
	expectStatus(t, second.get("/api/v1/auth/me"), http.StatusOK)

	// Disable MFA with password and a fresh code.
	disable := second.post("/api/v1/auth/mfa/disable", map[string]any{
		"password": "password123", "code": code,
	})
	expectStatus(t, disable, http.StatusNoContent)
	status = second.get("/api/v1/auth/mfa")
	expectStatus(t, status, http.StatusOK)
	if status.data["enabled"] != false {
		t.Fatalf("expected MFA disabled: %s", status.raw)
	}
	fresh := newTestClient(t, server.URL)
	direct := fresh.post("/api/v1/auth/login", map[string]any{
		"email": "alice@example.com", "password": "password123",
	})
	expectStatus(t, direct, http.StatusOK)
	if direct.data["user"] == nil || direct.data["mfa_required"] != nil {
		t.Fatalf("expected direct login after disabling MFA: %s", direct.raw)
	}
}

func TestAuthRateLimitFlow(t *testing.T) {
	server, _ := newTestServerWithConfig(t, nil, func(cfg *config.Config) {
		cfg.AuthRateLimit = 3
	})
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)

	for range 2 {
		resp := alice.post("/api/v1/auth/login", map[string]any{
			"email": "alice@example.com", "password": "wrong-password",
		})
		expectStatus(t, resp, http.StatusUnauthorized)
	}
	limited := alice.post("/api/v1/auth/login", map[string]any{
		"email": "alice@example.com", "password": "password123",
	})
	expectStatus(t, limited, http.StatusTooManyRequests)
	if errorCode(t, limited) != "rate_limited" {
		t.Fatalf("unexpected rate limit response: %s", limited.raw)
	}
	// Session lookups and non-auth routes are exempt from the limiter.
	expectStatus(t, alice.get("/api/v1/auth/me"), http.StatusOK)
	expectStatus(t, alice.get("/api/v1/courses"), http.StatusOK)
}

func TestBackupRestoreAndJobsFlow(t *testing.T) {
	backupDir := filepath.Join(t.TempDir(), "backups")
	server, application := newTestServerWithConfig(t, nil, func(cfg *config.Config) {
		cfg.BackupDir = backupDir
		cfg.BackupInterval = time.Hour
		cfg.BackupRetention = 2
	})
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)

	course := alice.post("/api/v1/courses", map[string]any{"title": "Backup Course"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)
	sections, _ := course.data["sections"].([]any)
	sectionID, _ := sections[0].(map[string]any)["id"].(string)
	img := image.NewRGBA(image.Rect(0, 0, 400, 400))
	img.Set(0, 0, color.RGBA{B: 255, A: 255})
	var imageBuf bytes.Buffer
	if err := png.Encode(&imageBuf, img); err != nil {
		t.Fatal(err)
	}
	imageBytes := imageBuf.Bytes()
	image := alice.upload("/api/v1/courses/"+courseID+"/resources/image", sectionID, "Diagram", "diagram.png", imageBytes)
	expectStatus(t, image, http.StatusCreated)
	imageID, _ := image.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)
	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{"title": "Lab", "max_score": 20})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	fileBytes := []byte("%PDF-1.4 backup test")
	uploaded := bob.uploadFile("/api/v1/assignments/"+assignmentID+"/submission/files", "report.pdf", fileBytes)
	expectStatus(t, uploaded, http.StatusCreated)
	fileID, _ := uploaded.data["id"].(string)

	// Jobs administration and schedule listing are owner-only.
	expectStatus(t, bob.get("/api/v1/admin/jobs"), http.StatusForbidden)
	expectStatus(t, bob.get("/api/v1/admin/backup"), http.StatusForbidden)
	anon := newTestClient(t, server.URL)
	expectStatus(t, anon.get("/api/v1/admin/backup"), http.StatusUnauthorized)
	jobsResp := alice.get("/api/v1/admin/jobs")
	expectStatus(t, jobsResp, http.StatusOK)
	schedules, _ := jobsResp.data["schedules"].([]any)
	seenSchedule := map[string]bool{}
	for _, item := range schedules {
		if s, ok := item.(map[string]any); ok {
			if jobType, _ := s["type"].(string); jobType != "" {
				seenSchedule[jobType] = true
			}
		}
	}
	for _, want := range []string{"cleanup.identity", "cleanup.invitations", "cleanup.jobs", "backup.auto"} {
		if !seenSchedule[want] {
			t.Errorf("missing schedule %q: %s", want, jobsResp.raw)
		}
	}

	// Download a backup through the owner endpoint.
	req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/admin/backup", nil)
	if err != nil {
		t.Fatal(err)
	}
	download, err := alice.client.Do(req)
	if err != nil {
		t.Fatalf("download backup: %v", err)
	}
	raw, err := io.ReadAll(download.Body)
	_ = download.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if download.StatusCode != http.StatusOK || download.Header.Get("Content-Type") != "application/zip" ||
		!strings.Contains(download.Header.Get("Content-Disposition"), "atrium-backup-") {
		t.Fatalf("unexpected backup response: status=%d headers=%v", download.StatusCode, download.Header)
	}
	manifest, err := platformbackup.Inspect(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("inspect backup: %v", err)
	}
	if len(manifest.Files) != 3 { // original image + thumbnail + submission file
		t.Fatalf("expected 3 files in backup, got %d: %+v", len(manifest.Files), manifest.Files)
	}
	seenFileKeys := map[string]bool{}
	for _, file := range manifest.Files {
		seenFileKeys[file.Key] = true
	}
	if !seenFileKeys[imageID] || !seenFileKeys[imageID+"-thumb"] || !seenFileKeys[fileID] {
		t.Fatalf("expected image and submission keys in backup: %+v", manifest.Files)
	}
	auditBefore := alice.get("/api/v1/audit/events?limit=200")
	expectStatus(t, auditBefore, http.StatusOK)
	if !strings.Contains(string(auditBefore.raw), `"backup.created"`) {
		t.Fatalf("missing backup.created audit event: %s", auditBefore.raw)
	}

	// Delete the course, then restore the backup.
	expectStatus(t, alice.delete("/api/v1/courses/"+courseID), http.StatusNoContent)
	expectStatus(t, alice.get("/api/v1/courses/"+courseID), http.StatusNotFound)
	if _, err := application.RestoreBackup(context.Background(), bytes.NewReader(raw), int64(len(raw))); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	restored := alice.get("/api/v1/courses/" + courseID)
	expectStatus(t, restored, http.StatusOK)
	imageResp := bob.get("/api/v1/courses/" + courseID + "/resources/" + imageID + "/image")
	expectStatus(t, imageResp, http.StatusOK)
	if !bytes.Equal(imageResp.raw, imageBytes) {
		t.Fatal("image bytes were not restored")
	}
	fileResp := bob.get("/api/v1/assignments/" + assignmentID + "/submission/files/" + fileID)
	expectStatus(t, fileResp, http.StatusOK)
	if !bytes.Equal(fileResp.raw, fileBytes) {
		t.Fatal("submission file bytes were not restored")
	}
	auditAfter := alice.get("/api/v1/audit/events?limit=200")
	expectStatus(t, auditAfter, http.StatusOK)
	if !strings.Contains(string(auditAfter.raw), `"backup.restored"`) {
		t.Fatalf("missing backup.restored audit event: %s", auditAfter.raw)
	}

	// The scheduled automatic backup writes a valid archive.
	if _, err := application.Jobs.Enqueue(context.Background(), "backup.auto", nil, time.Time{}); err != nil {
		t.Fatalf("enqueue auto backup: %v", err)
	}
	processed, err := application.Jobs.RunDue(context.Background())
	if err != nil || processed != 1 {
		t.Fatalf("run auto backup: processed=%d err=%v", processed, err)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("read backup dir: %v", err)
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "atrium-backup-") ||
		!strings.HasSuffix(entries[0].Name(), ".atrium-backup") {
		t.Fatalf("unexpected backup dir: %+v", entries)
	}
	autoFile, err := os.Open(filepath.Join(backupDir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = autoFile.Close() }()
	info, err := autoFile.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := platformbackup.Inspect(autoFile, info.Size()); err != nil {
		t.Fatalf("inspect auto backup: %v", err)
	}
	runs := alice.get("/api/v1/admin/jobs")
	expectStatus(t, runs, http.StatusOK)
	if !strings.Contains(string(runs.raw), `"backup.auto"`) {
		t.Fatalf("auto backup run missing from jobs response: %s", runs.raw)
	}
}

func TestPruneBackups(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"atrium-backup-20000101-000000.atrium-backup",
		"atrium-backup-20000102-000000.atrium-backup",
		"atrium-backup-20000103-000000.atrium-backup",
		"other.txt",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneBackups(dir, 2); err != nil {
		t.Fatalf("pruneBackups: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if len(names) != 3 || names[0] != "atrium-backup-20000102-000000.atrium-backup" ||
		names[1] != "atrium-backup-20000103-000000.atrium-backup" || names[2] != "other.txt" {
		t.Fatalf("unexpected remaining files: %v", names)
	}
	if err := pruneBackups(dir, 0); err == nil {
		t.Fatal("expected invalid retention error")
	}
}

func TestReportingSCORMAndLTIFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Physics"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobMe := bob.get("/api/v1/auth/me")
	bobID, _ := bobMe.data["user"].(map[string]any)["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)

	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{
		"title": "Lab", "max_score": 20,
	})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	expectStatus(t, bob.put("/api/v1/assignments/"+assignmentID+"/submission", map[string]any{"content": "done"}), http.StatusOK)
	expectStatus(t, alice.post("/api/v1/assignments/"+assignmentID+"/submissions/"+bobID+"/grade", map[string]any{
		"grade": 15, "feedback": "Good",
	}), http.StatusOK)

	question := alice.post("/api/v1/courses/"+courseID+"/questions", map[string]any{
		"prompt": "Unit of force?", "points": 10, "type": "multiple_choice",
		"options": []map[string]any{
			{"text": "Newton", "is_correct": true},
			{"text": "Watt", "is_correct": false},
		},
	})
	expectStatus(t, question, http.StatusCreated)
	questionID, _ := question.data["id"].(string)
	options, _ := question.data["options"].([]any)
	correctID := ""
	for _, raw := range options {
		option := raw.(map[string]any)
		if option["is_correct"] == true {
			correctID, _ = option["id"].(string)
		}
	}
	quiz := alice.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{
		"title": "Forces", "max_attempts": 2, "pass_score": 5, "review_mode": "immediate",
	})
	expectStatus(t, quiz, http.StatusCreated)
	quizID, _ := quiz.data["id"].(string)
	expectStatus(t, alice.put("/api/v1/quizzes/"+quizID+"/questions", map[string]any{
		"question_ids": []string{questionID},
	}), http.StatusOK)
	attempt := bob.post("/api/v1/quizzes/"+quizID+"/attempts", map[string]any{
		"answers": map[string]any{questionID: []string{correctID}},
	})
	expectStatus(t, attempt, http.StatusCreated)
	if attempt.data["passed"] != true || attempt.data["score"] != float64(10) {
		t.Fatalf("unexpected advanced quiz attempt: %s", attempt.raw)
	}
	if answers, _ := attempt.data["answers"].([]any); len(answers) != 1 {
		t.Fatalf("immediate review should expose answers: %s", attempt.raw)
	}

	// Reports.
	expectStatus(t, bob.get("/api/v1/courses/"+courseID+"/report"), http.StatusForbidden)
	report := alice.get("/api/v1/courses/" + courseID + "/report")
	expectStatus(t, report, http.StatusOK)
	summary, _ := report.data["summary"].(map[string]any)
	if summary["student_count"] != float64(1) || summary["assignment_count"] != float64(1) ||
		summary["quiz_count"] != float64(1) {
		t.Fatalf("unexpected report summary: %s", report.raw)
	}
	students, _ := report.data["students"].([]any)
	if len(students) != 1 {
		t.Fatalf("expected one student row: %s", report.raw)
	}
	student := students[0].(map[string]any)
	if student["total_earned"] != float64(25) || student["total_max"] != float64(30) ||
		student["percentage"] != float64(83.33) {
		t.Fatalf("unexpected student report row: %s", report.raw)
	}
	csvResp := alice.get("/api/v1/courses/" + courseID + "/report.csv")
	expectStatus(t, csvResp, http.StatusOK)
	if !strings.Contains(string(csvResp.raw), "bob@example.com") ||
		!strings.Contains(string(csvResp.raw), "25,30,83.33") {
		t.Fatalf("unexpected CSV export: %s", csvResp.raw)
	}

	// SCORM package import, launch, content and tracking.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for name, content := range map[string]string{
		"imsmanifest.xml": `<?xml version="1.0"?><manifest identifier="m" xmlns="http://www.imsproject.org/xsd/imscp_rootv1p1p2">
<metadata><schemaversion>1.2</schemaversion></metadata>
<organizations default="o1"><organization identifier="o1"><title>SCORM Demo</title>
<item identifier="i1" identifierref="r1"><title>Lesson</title></item></organization></organizations>
<resources><resource identifier="r1" type="webcontent" href="index.html"/></resources></manifest>`,
		"index.html": "<html><body>Hello SCORM</body></html>",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, content)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var uploadBuf bytes.Buffer
	form := multipart.NewWriter(&uploadBuf)
	part, err := form.CreateFormFile("file", "demo.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(zipBuf.Bytes())
	_ = form.WriteField("title", "")
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	uploadReq, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/courses/"+courseID+"/scorm", &uploadBuf)
	if err != nil {
		t.Fatal(err)
	}
	uploadReq.Header.Set("Content-Type", form.FormDataContentType())
	uploadReq.Header.Set("X-CSRF-Token", alice.csrf)
	uploadResp, err := alice.client.Do(uploadReq)
	if err != nil {
		t.Fatal(err)
	}
	uploadRaw, _ := io.ReadAll(uploadResp.Body)
	_ = uploadResp.Body.Close()
	if uploadResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload scorm: %d %s", uploadResp.StatusCode, uploadRaw)
	}
	var pkg struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(uploadRaw, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.Title != "SCORM Demo" || len(pkg.Items) != 1 || pkg.Items[0].ID != "i1" {
		t.Fatalf("unexpected SCORM package: %s", uploadRaw)
	}
	launch := bob.get("/api/v1/scorm/" + pkg.ID + "/launch")
	expectStatus(t, launch, http.StatusOK)
	if !strings.Contains(string(launch.raw), "/api/v1/scorm/runtime.js") ||
		!strings.Contains(string(launch.raw), "<iframe") ||
		!strings.Contains(string(launch.raw), `data-item="i1"`) {
		t.Fatalf("unexpected launch HTML: %s", launch.raw)
	}
	content := bob.get("/api/v1/scorm/" + pkg.ID + "/content/index.html")
	expectStatus(t, content, http.StatusOK)
	if !strings.Contains(string(content.raw), "Hello SCORM") {
		t.Fatalf("unexpected SCORM content: %s", content.raw)
	}
	itemAttempt := bob.post("/api/v1/scorm/"+pkg.ID+"/items/i1/attempt", map[string]any{
		"status": "passed", "score": 9, "max_score": 10,
		"lesson_location": "page-2", "suspend_data": "resume-token",
		"session_time_seconds": 42,
		"cmi_data":             map[string]any{"cmi.interactions.0.id": "q1"},
	})
	expectStatus(t, itemAttempt, http.StatusOK)
	gotItemAttempt := bob.get("/api/v1/scorm/" + pkg.ID + "/items/i1/attempt")
	expectStatus(t, gotItemAttempt, http.StatusOK)
	if gotItemAttempt.data["lesson_location"] != "page-2" ||
		gotItemAttempt.data["session_time_seconds"] != float64(42) {
		t.Fatalf("unexpected SCORM item attempt: %s", gotItemAttempt.raw)
	}
	launchResume := bob.get("/api/v1/scorm/" + pkg.ID + "/launch?item=i1")
	expectStatus(t, launchResume, http.StatusOK)
	if !strings.Contains(string(launchResume.raw), "resume-token") ||
		!strings.Contains(string(launchResume.raw), "page-2") {
		t.Fatalf("launch HTML missing resume data: %s", launchResume.raw)
	}
	expectStatus(t, bob.post("/api/v1/scorm/"+pkg.ID+"/items/missing/attempt", map[string]any{
		"status": "incomplete",
	}), http.StatusNotFound)
	gotAttempt := bob.get("/api/v1/scorm/" + pkg.ID + "/attempt")
	expectStatus(t, gotAttempt, http.StatusOK)
	items, _ := gotAttempt.data["items"].([]any)
	if gotAttempt.data["status"] != "passed" || len(items) != 1 {
		t.Fatalf("unexpected SCORM attempt after item update: %s", gotAttempt.raw)
	}
	scormAttempt := bob.post("/api/v1/scorm/"+pkg.ID+"/attempt", map[string]any{
		"status": "passed", "score": 9, "max_score": 10,
	})
	expectStatus(t, scormAttempt, http.StatusOK)
	expectStatus(t, bob.delete("/api/v1/scorm/"+pkg.ID), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/scorm/"+pkg.ID), http.StatusNoContent)

	// LTI 1.3 registration, launch initiation and signed authorization.
	jwks := newTestClient(t, server.URL).get("/api/v1/lti/jwks")
	expectStatus(t, jwks, http.StatusOK)
	if keys, _ := jwks.data["keys"].([]any); len(keys) != 1 {
		t.Fatalf("unexpected JWKS: %s", jwks.raw)
	}
	tool := alice.post("/api/v1/admin/lti-tools", map[string]any{
		"name": "External Lab", "client_id": "lab-client", "deployment_id": "lab-deploy",
		"initiate_login_url": "https://tool.example.com/lti/login",
		"launch_url":         "https://tool.example.com/lti/launch",
	})
	expectStatus(t, tool, http.StatusCreated)
	toolID, _ := tool.data["id"].(string)
	expectStatus(t, bob.post("/api/v1/admin/lti-tools", map[string]any{"name": "No"}), http.StatusForbidden)
	expectStatus(t, bob.delete("/api/v1/admin/lti-tools/"+toolID), http.StatusForbidden)
	tools := bob.get("/api/v1/lti/tools")
	expectStatus(t, tools, http.StatusOK)
	if list, _ := tools.data["tools"].([]any); len(list) != 1 {
		t.Fatalf("unexpected LTI tools: %s", tools.raw)
	}
	noRedirect := *alice.client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	launchReq, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/lti/tools/"+toolID+"/launch?course_id="+courseID, nil)
	if err != nil {
		t.Fatal(err)
	}
	launchResp, err := noRedirect.Do(launchReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = launchResp.Body.Close()
	if launchResp.StatusCode != http.StatusFound {
		t.Fatalf("lti launch status = %d", launchResp.StatusCode)
	}
	location, err := url.Parse(launchResp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location.Host != "tool.example.com" || location.Query().Get("client_id") != "lab-client" ||
		location.Query().Get("lti_message_hint") != courseID || location.Query().Get("login_hint") == "" {
		t.Fatalf("unexpected LTI initiation URL: %s", location.String())
	}
	authorizeParams := url.Values{}
	authorizeParams.Set("client_id", "lab-client")
	authorizeParams.Set("redirect_uri", "https://tool.example.com/lti/launch")
	authorizeParams.Set("state", "state-123")
	authorizeParams.Set("nonce", "nonce-123")
	authorizeParams.Set("lti_message_hint", courseID)
	authorizeParams.Set("login_hint", location.Query().Get("login_hint"))
	authorizeParams.Set("response_mode", "form_post")
	authorizeParams.Set("response_type", "id_token")
	authorizeResp := alice.get("/api/v1/lti/authorize?" + authorizeParams.Encode())
	expectStatus(t, authorizeResp, http.StatusOK)
	if !strings.Contains(string(authorizeResp.raw), `name="id_token"`) ||
		!strings.Contains(string(authorizeResp.raw), `action="https://tool.example.com/lti/launch"`) ||
		!strings.Contains(string(authorizeResp.raw), `name="state" value="state-123"`) {
		t.Fatalf("unexpected authorize HTML: %s", authorizeResp.raw)
	}
	expectStatus(t, alice.delete("/api/v1/admin/lti-tools/"+toolID), http.StatusNoContent)
}

func TestNotificationsFlow(t *testing.T) {
	mail := &testMailer{}
	server, application := newTestServerWithMailer(t, mail)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "History"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobMe := bob.get("/api/v1/auth/me")
	bobID, _ := bobMe.data["user"].(map[string]any)["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)
	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "alice@example.com", "role": "student",
	}), http.StatusForbidden)

	// Announcement notifies enrolled students, not the author.
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/announcements", map[string]any{
		"title": "Welcome", "body": "Course starts today",
	}), http.StatusCreated)
	list := bob.get("/api/v1/notifications")
	expectStatus(t, list, http.StatusOK)
	var items []any
	items, _ = list.data["notifications"].([]any)
	if len(items) != 1 || list.data["unread"] != float64(1) ||
		items[0].(map[string]any)["type"] != "announcement.created" {
		t.Fatalf("unexpected notifications: %s", list.raw)
	}
	if len(mail.messages) != 1 || mail.messages[0].To != "bob@example.com" ||
		mail.messages[0].Subject != "New announcement: Welcome" {
		t.Fatalf("unexpected notification emails: %+v", mail.messages)
	}
	aliceList := alice.get("/api/v1/notifications")
	expectStatus(t, aliceList, http.StatusOK)
	if list, _ := aliceList.data["notifications"].([]any); len(list) != 0 {
		t.Fatalf("actor should not receive course notification: %s", aliceList.raw)
	}
	notifID, _ := items[0].(map[string]any)["id"].(string)
	expectStatus(t, bob.post("/api/v1/notifications/"+notifID+"/read", map[string]any{}), http.StatusNoContent)
	if count := bob.get("/api/v1/notifications/unread-count"); count.data["count"] != float64(0) {
		t.Fatalf("unexpected unread count: %s", count.raw)
	}

	// Disable email delivery, then create a quiz: in-app only.
	prefs := bob.put("/api/v1/notifications/preferences", map[string]any{"email_enabled": false})
	expectStatus(t, prefs, http.StatusOK)
	if prefs.data["email_enabled"] != false {
		t.Fatalf("unexpected preferences: %s", prefs.raw)
	}
	mailCount := len(mail.messages)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{"title": "Quiz 1"}), http.StatusCreated)
	if len(mail.messages) != mailCount {
		t.Fatalf("email should be disabled: %+v", mail.messages)
	}

	// Assignment creation + grading notify the student.
	dueAt := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{
		"title": "Essay", "max_score": 20, "due_at": dueAt,
	})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	expectStatus(t, bob.put("/api/v1/assignments/"+assignmentID+"/submission", map[string]any{"content": "my essay"}), http.StatusOK)
	expectStatus(t, alice.post("/api/v1/assignments/"+assignmentID+"/submissions/"+bobID+"/grade", map[string]any{
		"grade": 17, "feedback": "Nice",
	}), http.StatusOK)

	// Forum discussion + reply notify course members/discussion author.
	forum := alice.post("/api/v1/courses/"+courseID+"/forums", map[string]any{"title": "General"})
	expectStatus(t, forum, http.StatusCreated)
	forumID, _ := forum.data["id"].(string)
	disc := bob.post("/api/v1/forums/"+forumID+"/discussions", map[string]any{"title": "Question", "body": "Help?"})
	expectStatus(t, disc, http.StatusCreated)
	discID, _ := disc.data["id"].(string)
	expectStatus(t, alice.post("/api/v1/discussions/"+discID+"/posts", map[string]any{"body": "Answer"}), http.StatusCreated)

	list = bob.get("/api/v1/notifications?limit=20")
	expectStatus(t, list, http.StatusOK)
	types := map[string]int{}
	for _, raw := range list.data["notifications"].([]any) {
		item := raw.(map[string]any)
		types[item["type"].(string)]++
	}
	for _, want := range []string{"announcement.created", "quiz.created", "assignment.created", "assignment.graded", "forum.post.created"} {
		if types[want] == 0 {
			t.Errorf("missing notification type %q in %v", want, types)
		}
	}
	// Mark all read and delete one notification.
	expectStatus(t, bob.post("/api/v1/notifications/read-all", map[string]any{}), http.StatusNoContent)
	afterRead := bob.get("/api/v1/notifications?limit=20")
	if afterRead.data["unread"] != float64(0) {
		t.Fatalf("expected no unread notifications: %s", afterRead.raw)
	}
	firstID, _ := afterRead.data["notifications"].([]any)[0].(map[string]any)["id"].(string)
	expectStatus(t, bob.delete("/api/v1/notifications/"+firstID), http.StatusNoContent)
	expectStatus(t, bob.delete("/api/v1/notifications/"+firstID), http.StatusNotFound)

	// Reminder job creates one deduplicated deadline notification per student.
	beforeReminder := len(bob.get("/api/v1/notifications?limit=100").data["notifications"].([]any))
	for range 2 {
		if _, err := application.Jobs.Enqueue(context.Background(), "notifications.reminders", nil, time.Time{}); err != nil {
			t.Fatalf("enqueue reminders: %v", err)
		}
		if processed, err := application.Jobs.RunDue(context.Background()); err != nil || processed != 1 {
			t.Fatalf("run reminders: processed=%d err=%v", processed, err)
		}
	}
	finalList := bob.get("/api/v1/notifications?limit=100")
	expectStatus(t, finalList, http.StatusOK)
	finalItems := finalList.data["notifications"].([]any)
	if len(finalItems) != beforeReminder+1 {
		t.Fatalf("expected exactly one reminder notification, got delta %d", len(finalItems)-beforeReminder)
	}
	if finalItems[0].(map[string]any)["type"] != "deadline.reminder" {
		t.Fatalf("expected newest notification to be a reminder: %++v", finalItems[0])
	}
	_ = mailCount
}

func TestWeightedGradebookCategoriesFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Weighted"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobID, _ := bob.get("/api/v1/auth/me").data["user"].(map[string]any)["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)

	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{"title": "Lab", "max_score": 20})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	expectStatus(t, bob.put("/api/v1/assignments/"+assignmentID+"/submission", map[string]any{"content": "done"}), http.StatusOK)
	expectStatus(t, alice.post("/api/v1/assignments/"+assignmentID+"/submissions/"+bobID+"/grade", map[string]any{
		"grade": 15, "feedback": "",
	}), http.StatusOK)
	manual := alice.post("/api/v1/courses/"+courseID+"/gradebook/items", map[string]any{"title": "Participation", "max_score": 10})
	expectStatus(t, manual, http.StatusCreated)
	manualID, _ := manual.data["manual_id"].(string)
	expectStatus(t, alice.put("/api/v1/gradebook/items/"+manualID+"/grades/"+bobID, map[string]any{
		"grade": 8, "feedback": "",
	}), http.StatusOK)

	book := alice.get("/api/v1/courses/" + courseID + "/gradebook")
	expectStatus(t, book, http.StatusOK)
	if book.data["weighted"] != false {
		t.Fatalf("expected unweighted gradebook: %s", book.raw)
	}
	rows, _ := book.data["rows"].([]any)
	if rows[0].(map[string]any)["percentage"] != float64(76.67) {
		t.Fatalf("unexpected unweighted percentage: %s", book.raw)
	}

	expectStatus(t, bob.post("/api/v1/courses/"+courseID+"/gradebook/categories", map[string]any{
		"title": "No", "weight": 10,
	}), http.StatusForbidden)
	cat1 := alice.post("/api/v1/courses/"+courseID+"/gradebook/categories", map[string]any{"title": "Tests", "weight": 50})
	expectStatus(t, cat1, http.StatusCreated)
	cat1ID, _ := cat1.data["id"].(string)
	cat2 := alice.post("/api/v1/courses/"+courseID+"/gradebook/categories", map[string]any{"title": "Participation", "weight": 50})
	expectStatus(t, cat2, http.StatusCreated)
	cat2ID, _ := cat2.data["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/gradebook/categories", map[string]any{
		"title": "Too much", "weight": 1,
	}), http.StatusBadRequest)
	expectStatus(t, alice.put("/api/v1/gradebook/categories/"+cat1ID+"/items", map[string]any{
		"item_keys": []string{"assignment:" + assignmentID},
	}), http.StatusOK)
	expectStatus(t, alice.put("/api/v1/gradebook/categories/"+cat2ID+"/items", map[string]any{
		"item_keys": []string{"manual:" + manualID},
	}), http.StatusOK)

	weighted := alice.get("/api/v1/courses/" + courseID + "/gradebook")
	expectStatus(t, weighted, http.StatusOK)
	if weighted.data["weighted"] != true {
		t.Fatalf("expected weighted gradebook: %s", weighted.raw)
	}
	weightedRows, _ := weighted.data["rows"].([]any)
	bobRow := weightedRows[0].(map[string]any)
	if bobRow["percentage"] != float64(77.5) || bobRow["total_earned"] != float64(23) ||
		bobRow["total_max"] != float64(30) {
		t.Fatalf("unexpected weighted row: %s", weighted.raw)
	}
	if cats, _ := weighted.data["categories"].([]any); len(cats) != 2 {
		t.Fatalf("expected 2 categories: %s", weighted.raw)
	}
	bobBook := bob.get("/api/v1/courses/" + courseID + "/gradebook")
	expectStatus(t, bobBook, http.StatusOK)
	if bobBook.data["weighted"] != true || bobBook.data["rows"].([]any)[0].(map[string]any)["percentage"] != float64(77.5) {
		t.Fatalf("unexpected student weighted view: %s", bobBook.raw)
	}
	report := alice.get("/api/v1/courses/" + courseID + "/report")
	expectStatus(t, report, http.StatusOK)
	reportStudent := report.data["students"].([]any)[0].(map[string]any)
	if reportStudent["percentage"] != float64(77.5) {
		t.Fatalf("report should use weighted percentage: %s", report.raw)
	}
	expectStatus(t, alice.patch("/api/v1/gradebook/categories/"+cat1ID, map[string]any{"weight": 60}), http.StatusBadRequest)
	expectStatus(t, alice.delete("/api/v1/gradebook/categories/"+cat2ID), http.StatusNoContent)
	expectStatus(t, bob.delete("/api/v1/gradebook/categories/"+cat1ID), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/gradebook/categories/"+cat1ID), http.StatusNoContent)
}

func TestCourseFilesFlow(t *testing.T) {
	server, application := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Files 101"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)

	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	_ = form.WriteField("title", "Syllabus")
	_ = form.WriteField("description", "Course syllabus")
	part, err := form.CreateFormFile("file", "syllabus.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("Week 1: Introduction\n"))
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/courses/"+courseID+"/files", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-CSRF-Token", alice.csrf)
	resp, err := alice.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload file: %d %s", resp.StatusCode, raw)
	}
	var uploaded struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		FileName string `json:"file_name"`
	}
	if err := json.Unmarshal(raw, &uploaded); err != nil {
		t.Fatal(err)
	}
	if uploaded.Title != "Syllabus" || uploaded.FileName != "syllabus.txt" {
		t.Fatalf("unexpected file response: %s", raw)
	}

	list := bob.get("/api/v1/courses/" + courseID + "/files")
	expectStatus(t, list, http.StatusOK)
	if files, _ := list.data["files"].([]any); len(files) != 1 {
		t.Fatalf("unexpected file list: %s", list.raw)
	}
	download := bob.get("/api/v1/files/" + uploaded.ID + "/download")
	expectStatus(t, download, http.StatusOK)
	if string(download.raw) != "Week 1: Introduction\n" {
		t.Fatalf("unexpected download: %q", download.raw)
	}
	// Backup includes the uploaded file key.
	var backup bytes.Buffer
	if _, err := application.Backup(context.Background(), &backup); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	manifest, err := platformbackup.Inspect(bytes.NewReader(backup.Bytes()), int64(backup.Len()))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range manifest.Files {
		if f.Key == uploaded.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("uploaded course file missing from backup: %+v", manifest.Files)
	}
	expectStatus(t, bob.delete("/api/v1/files/"+uploaded.ID), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/files/"+uploaded.ID), http.StatusNoContent)
	expectStatus(t, bob.get("/api/v1/files/"+uploaded.ID+"/download"), http.StatusNotFound)
	audit := alice.get("/api/v1/audit/events?limit=100")
	expectStatus(t, audit, http.StatusOK)
	if !strings.Contains(string(audit.raw), "file.uploaded") || !strings.Contains(string(audit.raw), "file.deleted") {
		t.Fatalf("missing file audit events: %s", audit.raw)
	}
}

func TestCourseCompletionFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Completion Course"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobID, _ := bob.get("/api/v1/auth/me").data["user"].(map[string]any)["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)

	report := alice.get("/api/v1/courses/" + courseID + "/completion")
	expectStatus(t, report, http.StatusOK)
	if report.data["enabled"] != false {
		t.Fatalf("completion should be disabled by default: %s", report.raw)
	}
	expectStatus(t, bob.get("/api/v1/courses/"+courseID+"/completion/settings"), http.StatusForbidden)
	expectStatus(t, bob.put("/api/v1/courses/"+courseID+"/completion/settings", map[string]any{
		"enabled": true, "require_assignments": true, "require_quizzes": true, "min_grade_percent": 60,
	}), http.StatusForbidden)
	expectStatus(t, alice.put("/api/v1/courses/"+courseID+"/completion/settings", map[string]any{
		"enabled": true, "require_assignments": true, "require_quizzes": true, "min_grade_percent": 101,
	}), http.StatusBadRequest)
	settings := alice.put("/api/v1/courses/"+courseID+"/completion/settings", map[string]any{
		"enabled": true, "require_assignments": true, "require_quizzes": true, "min_grade_percent": 60,
	})
	expectStatus(t, settings, http.StatusOK)
	if settings.data["enabled"] != true || settings.data["min_grade_percent"] != float64(60) {
		t.Fatalf("unexpected settings: %s", settings.raw)
	}

	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{"title": "Lab", "max_score": 20})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	question := alice.post("/api/v1/courses/"+courseID+"/questions", map[string]any{
		"prompt": "2+2", "points": 10,
		"options": []map[string]any{
			{"text": "4", "is_correct": true}, {"text": "5", "is_correct": false},
		},
	})
	expectStatus(t, question, http.StatusCreated)
	questionID, _ := question.data["id"].(string)
	correctID := question.data["options"].([]any)[0].(map[string]any)["id"].(string)
	quiz := alice.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{
		"title": "Quiz", "pass_score": 5,
	})
	expectStatus(t, quiz, http.StatusCreated)
	quizID, _ := quiz.data["id"].(string)
	expectStatus(t, alice.put("/api/v1/quizzes/"+quizID+"/questions", map[string]any{"question_ids": []string{questionID}}), http.StatusOK)

	incomplete := alice.get("/api/v1/courses/" + courseID + "/completion")
	expectStatus(t, incomplete, http.StatusOK)
	if incomplete.data["completed_count"] != float64(0) {
		t.Fatalf("student should be incomplete initially: %s", incomplete.raw)
	}
	expectStatus(t, bob.put("/api/v1/assignments/"+assignmentID+"/submission", map[string]any{"content": "ok"}), http.StatusOK)
	expectStatus(t, alice.post("/api/v1/assignments/"+assignmentID+"/submissions/"+bobID+"/grade", map[string]any{"grade": 15, "feedback": ""}), http.StatusOK)
	expectStatus(t, bob.post("/api/v1/quizzes/"+quizID+"/attempts", map[string]any{
		"answers": map[string]any{questionID: []string{correctID}},
	}), http.StatusCreated)
	// Quiz is passed, assignment submitted, but grade is auto-calculated only when gradebook includes items; grade should be 25/30 >= 60%.
	complete := alice.get("/api/v1/courses/" + courseID + "/completion")
	expectStatus(t, complete, http.StatusOK)
	if complete.data["completed_count"] != float64(1) {
		t.Fatalf("student should be complete: %s", complete.raw)
	}
	students := complete.data["students"].([]any)
	row := students[0].(map[string]any)
	if row["complete"] != true || row["completed_at"] == "" || row["assignments_submitted"] != float64(1) ||
		row["quizzes_passed"] != float64(1) || row["grade_percentage"] != float64(83.33) {
		t.Fatalf("unexpected completion row: %s", complete.raw)
	}
	own := bob.get("/api/v1/courses/" + courseID + "/completion")
	expectStatus(t, own, http.StatusOK)
	if len(own.data["students"].([]any)) != 1 || own.data["students"].([]any)[0].(map[string]any)["complete"] != true {
		t.Fatalf("unexpected student completion view: %s", own.raw)
	}
	// The student received a single course.completed notification, not one per read.
	notes := bob.get("/api/v1/notifications?limit=100")
	expectStatus(t, notes, http.StatusOK)
	completedNotifications := 0
	for _, raw := range notes.data["notifications"].([]any) {
		if raw.(map[string]any)["type"] == "course.completed" {
			completedNotifications++
		}
	}
	if completedNotifications != 1 {
		t.Fatalf("expected one course.completed notification, got %d: %s", completedNotifications, notes.raw)
	}
	expectStatus(t, alice.get("/api/v1/courses/"+courseID+"/completion"), http.StatusOK)
	// Completion persists even if the bar is raised.
	expectStatus(t, alice.put("/api/v1/courses/"+courseID+"/completion/settings", map[string]any{
		"enabled": true, "require_assignments": true, "require_quizzes": true, "min_grade_percent": 100,
	}), http.StatusOK)
	persisted := alice.get("/api/v1/courses/" + courseID + "/completion")
	expectStatus(t, persisted, http.StatusOK)
	if persisted.data["students"].([]any)[0].(map[string]any)["complete"] != true {
		t.Fatalf("completion should persist: %s", persisted.raw)
	}
	audit := alice.get("/api/v1/audit/events?limit=100")
	if !strings.Contains(string(audit.raw), "course.completion.settings.updated") {
		t.Fatalf("missing completion audit event: %s", audit.raw)
	}
}

func TestQuestionAttachmentFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Visual Quiz"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)
	question := alice.post("/api/v1/courses/"+courseID+"/questions", map[string]any{
		"prompt": "Which shape?", "points": 1,
		"options": []map[string]any{
			{"text": "Square", "is_correct": true}, {"text": "Circle", "is_correct": false},
		},
	})
	expectStatus(t, question, http.StatusCreated)
	questionID, _ := question.data["id"].(string)
	imageBytes := testImagePNG(t)

	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)

	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	part, err := form.CreateFormFile("file", "shape.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(imageBytes)
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/questions/"+questionID+"/attachment", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-CSRF-Token", alice.csrf)
	resp, err := alice.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload question attachment: %d %s", resp.StatusCode, raw)
	}
	attachment := bob.get("/api/v1/questions/" + questionID + "/attachment")
	expectStatus(t, attachment, http.StatusOK)
	if !bytes.Equal(attachment.raw, imageBytes) {
		t.Fatal("attachment bytes mismatch")
	}
	questions := alice.get("/api/v1/courses/" + courseID + "/questions")
	expectStatus(t, questions, http.StatusOK)
	q := questions.data["questions"].([]any)[0].(map[string]any)
	if q["attachment"].(map[string]any)["file_name"] != "shape.png" {
		t.Fatalf("question attachment metadata missing: %s", questions.raw)
	}
	quiz := alice.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{"title": "Visual"})
	expectStatus(t, quiz, http.StatusCreated)
	quizID, _ := quiz.data["id"].(string)
	expectStatus(t, alice.put("/api/v1/quizzes/"+quizID+"/questions", map[string]any{"question_ids": []string{questionID}}), http.StatusOK)
	detail := bob.get("/api/v1/quizzes/" + quizID)
	expectStatus(t, detail, http.StatusOK)
	quizQuestion := detail.data["questions"].([]any)[0].(map[string]any)
	if quizQuestion["attachment"].(map[string]any)["mime_type"] != "image/png" {
		t.Fatalf("student quiz question missing attachment: %s", detail.raw)
	}
	expectStatus(t, bob.delete("/api/v1/questions/"+questionID+"/attachment"), http.StatusForbidden)
	expectStatus(t, alice.delete("/api/v1/questions/"+questionID+"/attachment"), http.StatusNoContent)
	expectStatus(t, bob.get("/api/v1/questions/"+questionID+"/attachment"), http.StatusNotFound)
}

func TestGroupRestrictedActivitiesFlow(t *testing.T) {
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Restricted Course"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)

	registerStudent := func(email, name string) (*testClient, string) {
		client := newTestClient(t, server.URL)
		resp := client.post("/api/v1/auth/register", map[string]any{
			"email": email, "password": "password123", "display_name": name,
		})
		expectStatus(t, resp, http.StatusCreated)
		client.setCSRF(resp)
		me := client.get("/api/v1/auth/me")
		id, _ := me.data["user"].(map[string]any)["id"].(string)
		expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
			"email": email, "role": "student",
		}), http.StatusCreated)
		return client, id
	}
	bob, bobID := registerStudent("bob@example.com", "Bob")
	carol, carolID := registerStudent("carol@example.com", "Carol")

	groupA := alice.post("/api/v1/courses/"+courseID+"/groups", map[string]any{"name": "Group A", "description": ""})
	expectStatus(t, groupA, http.StatusCreated)
	groupAID, _ := groupA.data["id"].(string)
	expectStatus(t, alice.put("/api/v1/groups/"+groupAID+"/members", map[string]any{"user_ids": []string{bobID}}), http.StatusOK)
	groupB := alice.post("/api/v1/courses/"+courseID+"/groups", map[string]any{"name": "Group B", "description": ""})
	expectStatus(t, groupB, http.StatusCreated)
	groupBID, _ := groupB.data["id"].(string)
	expectStatus(t, alice.put("/api/v1/groups/"+groupBID+"/members", map[string]any{"user_ids": []string{carolID}}), http.StatusOK)

	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{"title": "Group A Lab", "max_score": 20})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	quiz := alice.post("/api/v1/courses/"+courseID+"/quizzes", map[string]any{"title": "Group B Quiz"})
	expectStatus(t, quiz, http.StatusCreated)
	quizID, _ := quiz.data["id"].(string)
	forum := alice.post("/api/v1/courses/"+courseID+"/forums", map[string]any{"title": "Group A Forum", "description": ""})
	expectStatus(t, forum, http.StatusCreated)
	forumID, _ := forum.data["id"].(string)

	// Initially unrestricted.
	if list := bob.get("/api/v1/courses/" + courseID + "/assignments"); len(list.data["assignments"].([]any)) != 1 {
		t.Fatalf("expected assignment initially visible: %s", list.raw)
	}
	expectStatus(t, carol.get("/api/v1/assignments/"+assignmentID), http.StatusOK)

	restrict := func(contentType, contentID string, groupIDs []string) {
		resp := alice.put("/api/v1/courses/"+courseID+"/group-restrictions", map[string]any{
			"content_type": contentType, "content_id": contentID, "group_ids": groupIDs,
		})
		expectStatus(t, resp, http.StatusOK)
	}
	restrict("assignment", assignmentID, []string{groupAID})
	restrict("quiz", quizID, []string{groupBID})
	restrict("forum", forumID, []string{groupAID})

	bobAssignments := bob.get("/api/v1/courses/" + courseID + "/assignments")
	carolAssignments := carol.get("/api/v1/courses/" + courseID + "/assignments")
	if len(bobAssignments.data["assignments"].([]any)) != 1 || len(carolAssignments.data["assignments"].([]any)) != 0 {
		t.Fatalf("assignment restriction failed: bob=%s carol=%s", bobAssignments.raw, carolAssignments.raw)
	}
	expectStatus(t, bob.get("/api/v1/assignments/"+assignmentID), http.StatusOK)
	expectStatus(t, carol.get("/api/v1/assignments/"+assignmentID), http.StatusNotFound)
	expectStatus(t, carol.put("/api/v1/assignments/"+assignmentID+"/submission", map[string]any{"content": "no"}), http.StatusNotFound)

	bobQuizzes := bob.get("/api/v1/courses/" + courseID + "/quizzes")
	carolQuizzes := carol.get("/api/v1/courses/" + courseID + "/quizzes")
	if len(bobQuizzes.data["quizzes"].([]any)) != 0 || len(carolQuizzes.data["quizzes"].([]any)) != 1 {
		t.Fatalf("quiz restriction failed: bob=%s carol=%s", bobQuizzes.raw, carolQuizzes.raw)
	}
	expectStatus(t, carol.get("/api/v1/quizzes/"+quizID), http.StatusOK)
	expectStatus(t, bob.get("/api/v1/quizzes/"+quizID), http.StatusNotFound)

	bobForums := bob.get("/api/v1/courses/" + courseID + "/forums")
	carolForums := carol.get("/api/v1/courses/" + courseID + "/forums")
	if len(bobForums.data["forums"].([]any)) != 1 || len(carolForums.data["forums"].([]any)) != 0 {
		t.Fatalf("forum restriction failed: bob=%s carol=%s", bobForums.raw, carolForums.raw)
	}
	expectStatus(t, bob.get("/api/v1/forums/"+forumID), http.StatusOK)
	expectStatus(t, carol.get("/api/v1/forums/"+forumID), http.StatusNotFound)

	restrictions := alice.get("/api/v1/courses/" + courseID + "/group-restrictions?content_type=assignment&content_id=" + assignmentID)
	expectStatus(t, restrictions, http.StatusOK)
	if ids := restrictions.data["group_ids"].([]any); len(ids) != 1 || ids[0] != groupAID {
		t.Fatalf("unexpected restrictions: %s", restrictions.raw)
	}
	expectStatus(t, bob.get("/api/v1/courses/"+courseID+"/group-restrictions?content_type=assignment&content_id="+assignmentID), http.StatusForbidden)
	expectStatus(t, alice.put("/api/v1/courses/"+courseID+"/group-restrictions", map[string]any{
		"content_type": "unknown", "content_id": assignmentID, "group_ids": []string{groupAID},
	}), http.StatusBadRequest)
	// Clear restrictions -> visible to everyone again.
	restrict("assignment", assignmentID, []string{})
	if len(carol.get("/api/v1/courses/" + courseID + "/assignments").data["assignments"].([]any)) != 1 {
		t.Fatal("cleared restriction should restore visibility")
	}
	audit := alice.get("/api/v1/audit/events?limit=100")
	if !strings.Contains(string(audit.raw), "groups.restrictions.updated") {
		t.Fatalf("missing restriction audit event: %s", audit.raw)
	}
}

func TestSCIMProvisioningFlow(t *testing.T) {
	const token = "test-scim-token"
	server, _ := newTestServerWithConfig(t, nil, func(cfg *config.Config) {
		cfg.ScimToken = token
	})
	scimReq := func(method, path, authToken string, body any) (int, map[string]any, http.Header) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, server.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/scim+json")
		}
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var parsed map[string]any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &parsed)
		}
		return resp.StatusCode, parsed, resp.Header
	}

	if status, _, _ := scimReq(http.MethodGet, "/scim/v2/Users", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d", status)
	}
	if status, _, _ := scimReq(http.MethodGet, "/scim/v2/Users", "wrong-token", nil); status != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", status)
	}
	status, createdBody, _ := scimReq(http.MethodPost, "/scim/v2/Users", token, map[string]any{
		"schemas":     []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName":    "alice@example.com",
		"displayName": "Alice SCIM",
		"name":        map[string]any{"givenName": "Alice", "familyName": "SCIM"},
		"emails":      []map[string]any{{"value": "alice@example.com", "primary": true}},
	})
	if status != http.StatusCreated {
		t.Fatalf("create user: %d %+v", status, createdBody)
	}
	if createdBody["userName"] != "alice@example.com" || createdBody["displayName"] != "Alice SCIM" || createdBody["active"] != true {
		t.Fatalf("unexpected SCIM user: %+v", createdBody)
	}
	aliceID := ""
	if _, list, _ := scimReq(http.MethodGet, `/scim/v2/Users?filter=userName%20eq%20%22alice%40example.com%22`, token, nil); true {
		if list["totalResults"] != float64(1) {
			t.Fatalf("unexpected filtered users: %+v", list)
		}
		_resource := list["Resources"].([]any)[0].(map[string]any)
		aliceID, _ = _resource["id"].(string)
	}
	if status, _, _ := scimReq(http.MethodPost, "/scim/v2/Users", token, map[string]any{
		"userName": "alice@example.com", "displayName": "Duplicate",
	}); status != http.StatusConflict {
		t.Fatalf("duplicate create status = %d", status)
	}
	if status, _, _ := scimReq(http.MethodGet, `/scim/v2/Users?filter=bad`, token, nil); status != http.StatusBadRequest {
		t.Fatalf("invalid filter status = %d", status)
	}
	if status, _, _ := scimReq(http.MethodPost, "/scim/v2/Users", token, map[string]any{
		"schemas":     []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName":    "bob@example.com",
		"displayName": "Bob SCIM",
	}); status != http.StatusCreated {
		t.Fatalf("create bob status = %d", status)
	}
	bobList, bobBody, _ := scimReq(http.MethodGet, `/scim/v2/Users?filter=userName%20eq%20%22bob%40example.com%22`, token, nil)
	if bobList != http.StatusOK {
		t.Fatalf("filter bob status = %d", bobList)
	}
	bobID, _ := bobBody["Resources"].([]any)[0].(map[string]any)["id"].(string)

	// Deactivate alice via PATCH, then verify login is rejected and reactivate.
	patch := func(path string, ops []map[string]any) (int, map[string]any) {
		status, body, _ := scimReq(http.MethodPatch, path, token, map[string]any{
			"schemas":    []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
			"Operations": ops,
		})
		return status, body
	}
	if status, body := patch("/scim/v2/Users/"+aliceID, []map[string]any{
		{"op": "replace", "path": "active", "value": false},
	}); status != http.StatusOK || body["active"] != false {
		t.Fatalf("deactivate user: %d %+v", status, body)
	}
	login := newTestClient(t, server.URL).post("/api/v1/auth/login", map[string]any{
		"email": "alice@example.com", "password": "x",
	})
	expectStatus(t, login, http.StatusUnauthorized)
	if status, body := patch("/scim/v2/Users/"+aliceID, []map[string]any{
		{"op": "replace", "path": "active", "value": true},
		{"op": "replace", "path": "displayName", "value": "Alice Updated"},
	}); status != http.StatusOK || body["active"] != true || body["displayName"] != "Alice Updated" {
		t.Fatalf("reactivate user: %d %+v", status, body)
	}

	// SCIM groups map to organization cohorts.
	status, group, header := scimReq(http.MethodPost, "/scim/v2/Groups", token, map[string]any{
		"schemas":     []string{"urn:ietf:params:scim:schemas:core:2.0:Group"},
		"displayName": "Team A",
		"members":     []map[string]any{{"value": bobID}},
	})
	if status != http.StatusCreated {
		t.Fatalf("create group: %d %+v", status, group)
	}
	groupID, _ := group["id"].(string)
	if header.Get("Location") != "/scim/v2/Groups/"+groupID || len(group["members"].([]any)) != 1 {
		t.Fatalf("unexpected group response: %+v", group)
	}
	if status, body := patch("/scim/v2/Groups/"+groupID, []map[string]any{
		{"op": "replace", "path": "displayName", "value": "Team B"},
		{"op": "add", "path": "members", "value": []map[string]any{{"value": aliceID}}},
	}); status != http.StatusOK || body["displayName"] != "Team B" || len(body["members"].([]any)) != 2 {
		t.Fatalf("patch group: %d %+v", status, body)
	}
	if status, body := patch("/scim/v2/Groups/"+groupID, []map[string]any{
		{"op": "remove", "path": "members", "value": []map[string]any{{"value": bobID}}},
	}); status != http.StatusOK || len(body["members"].([]any)) != 1 {
		t.Fatalf("remove group member: %d %+v", status, body)
	}
	if status, body, _ := scimReq(http.MethodGet, `/scim/v2/Groups?filter=displayName%20eq%20%22Team%20B%22`, token, nil); status != http.StatusOK || body["totalResults"] != float64(1) {
		t.Fatalf("list filtered groups: %d %+v", status, body)
	}
	if status, _, _ := scimReq(http.MethodDelete, "/scim/v2/Groups/"+groupID, token, nil); status != http.StatusNoContent {
		t.Fatalf("delete group status = %d", status)
	}
	if status, _, _ := scimReq(http.MethodGet, "/scim/v2/Groups/"+groupID, token, nil); status != http.StatusNotFound {
		t.Fatalf("deleted group status = %d", status)
	}
	// SCIM DELETE deactivates the user.
	if status, _, _ := scimReq(http.MethodDelete, "/scim/v2/Users/"+bobID, token, nil); status != http.StatusNoContent {
		t.Fatalf("delete user status = %d", status)
	}
	if status, body, _ := scimReq(http.MethodGet, "/scim/v2/Users/"+bobID, token, nil); status != http.StatusOK || body["active"] != false {
		t.Fatalf("deleted user should be inactive: %d %+v", status, body)
	}
}

func TestWebhooksFlow(t *testing.T) {
	server, application := newTestServer(t)
	type receivedHook struct {
		event, delivery, signature string
		body                       []byte
	}
	var mu sync.Mutex
	var received []receivedHook
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received = append(received, receivedHook{
			event: r.Header.Get("X-Atrium-Event"), delivery: r.Header.Get("X-Atrium-Delivery"),
			signature: r.Header.Get("X-Atrium-Signature"), body: body,
		})
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()

	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)

	expectStatus(t, bob.get("/api/v1/admin/webhooks"), http.StatusForbidden)
	expectStatus(t, alice.post("/api/v1/admin/webhooks", map[string]any{
		"url": "ftp://invalid", "events": []string{"*"},
	}), http.StatusBadRequest)
	created := alice.post("/api/v1/admin/webhooks", map[string]any{
		"url": receiver.URL, "description": "Integration hook",
		"events": []string{"course.created", "assignment.created"},
	})
	expectStatus(t, created, http.StatusCreated)
	webhookID, _ := created.data["id"].(string)
	secret, _ := created.data["secret"].(string)
	if webhookID == "" || secret == "" {
		t.Fatalf("missing webhook id/secret: %s", created.raw)
	}
	list := alice.get("/api/v1/admin/webhooks")
	expectStatus(t, list, http.StatusOK)
	if strings.Contains(string(list.raw), secret) {
		t.Fatalf("list must not expose secret: %s", list.raw)
	}
	if hooks, _ := list.data["webhooks"].([]any); len(hooks) != 1 {
		t.Fatalf("unexpected webhook list: %s", list.raw)
	}

	course := alice.post("/api/v1/courses", map[string]any{"title": "Hooked Course"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)
	if _, err := application.Jobs.Enqueue(context.Background(), "webhooks.deliver", nil, time.Time{}); err != nil {
		t.Fatalf("enqueue webhook job: %v", err)
	}
	if processed, err := application.Jobs.RunDue(context.Background()); err != nil || processed != 1 {
		t.Fatalf("run webhook job: processed=%d err=%v", processed, err)
	}
	mu.Lock()
	if len(received) != 1 || received[0].event != "course.created" || received[0].signature == "" {
		t.Fatalf("unexpected received webhook: %+v", received)
	}
	expectedMAC := hmac.New(sha256.New, []byte(secret))
	_, _ = expectedMAC.Write(received[0].body)
	if received[0].signature != "sha256="+hex.EncodeToString(expectedMAC.Sum(nil)) {
		t.Fatalf("signature mismatch: %q", received[0].signature)
	}
	mu.Unlock()

	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{"title": "Task", "max_score": 10}), http.StatusCreated)
	if _, err := application.Jobs.Enqueue(context.Background(), "webhooks.deliver", nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if processed, err := application.Jobs.RunDue(context.Background()); err != nil || processed != 1 {
		t.Fatalf("second webhook job: %d %v", processed, err)
	}
	deliveries := alice.get("/api/v1/admin/webhooks/deliveries")
	expectStatus(t, deliveries, http.StatusOK)
	items := deliveries.data["deliveries"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 deliveries: %s", deliveries.raw)
	}
	for _, raw := range items {
		item := raw.(map[string]any)
		if item["status"] != "succeeded" || item["attempts"] != float64(1) {
			t.Fatalf("unexpected delivery: %+v", item)
		}
	}
	expectStatus(t, bob.get("/api/v1/admin/webhooks/deliveries"), http.StatusForbidden)

	updated := alice.patch("/api/v1/admin/webhooks/"+webhookID, map[string]any{"enabled": false})
	expectStatus(t, updated, http.StatusOK)
	if updated.data["enabled"] != false {
		t.Fatalf("webhook should be disabled: %s", updated.raw)
	}
	expectStatus(t, alice.delete("/api/v1/admin/webhooks/"+webhookID), http.StatusNoContent)
	expectStatus(t, alice.delete("/api/v1/admin/webhooks/"+webhookID), http.StatusNotFound)
	audit := alice.get("/api/v1/audit/events?limit=100")
	if !strings.Contains(string(audit.raw), "webhook.created") || !strings.Contains(string(audit.raw), "webhook.deleted") {
		t.Fatalf("missing webhook audit events: %s", audit.raw)
	}
}

func TestSAMLProviderWiringFlow(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/samlmetadata+xml")
		_, _ = io.WriteString(w, `<?xml version="1.0"?>
<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://idp.example/metadata">
  <md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
    <md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://idp.example/sso"/>
  </md:IDPSSODescriptor>
</md:EntityDescriptor>`)
	}))
	defer idp.Close()
	server, _ := newTestServerWithConfig(t, nil, func(cfg *config.Config) {
		cfg.SAMLIDPMetadata = idp.URL + "/metadata"
		cfg.SAMLLabel = "ENT"
		cfg.PublicURL = "http://atrium.test"
	})
	client := newTestClient(t, server.URL)
	providers := client.get("/api/v1/auth/providers")
	expectStatus(t, providers, http.StatusOK)
	if providers.data["saml_enabled"] != true || providers.data["saml_label"] != "ENT" ||
		providers.data["saml_login_url"] != "/api/v1/auth/saml/login" {
		t.Fatalf("unexpected providers: %s", providers.raw)
	}
	metadata := client.get("/api/v1/auth/saml/metadata")
	expectStatus(t, metadata, http.StatusOK)
	if !strings.Contains(string(metadata.raw), "EntityDescriptor") || !strings.Contains(string(metadata.raw), "AssertionConsumerService") {
		t.Fatalf("unexpected SP metadata: %s", metadata.raw)
	}
	noRedirect := *client.client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/auth/saml/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "https://idp.example/sso?SAMLRequest=") {
		t.Fatalf("unexpected SAML login redirect: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestLTIAdvantageFlow(t *testing.T) {
	toolKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwk := jose.JSONWebKey{Key: &toolKey.PublicKey, KeyID: "tool-key", Algorithm: "RS256", Use: "sig"}
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []jose.JSONWebKey{jwk}})
	}))
	defer jwksServer.Close()
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	course := alice.post("/api/v1/courses", map[string]any{"title": "LTI Course"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)
	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobID, _ := bob.get("/api/v1/auth/me").data["user"].(map[string]any)["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)
	assignment := alice.post("/api/v1/courses/"+courseID+"/assignments", map[string]any{"title": "Lab", "max_score": 20})
	expectStatus(t, assignment, http.StatusCreated)
	assignmentID, _ := assignment.data["id"].(string)
	expectStatus(t, bob.put("/api/v1/assignments/"+assignmentID+"/submission", map[string]any{"content": "work"}), http.StatusOK)

	tool := alice.post("/api/v1/admin/lti-tools", map[string]any{
		"name": "Advantage Tool", "client_id": "adv-client", "deployment_id": "adv-deploy",
		"initiate_login_url": "https://tool.example.com/lti/login",
		"launch_url":         "https://tool.example.com/lti/launch",
		"jwks_url":           jwksServer.URL + "/keys",
	})
	expectStatus(t, tool, http.StatusCreated)
	if tool.data["jwks_url"] != jwksServer.URL+"/keys" {
		t.Fatalf("unexpected tool: %s", tool.raw)
	}

	signer, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.RS256,
		Key:       jose.JSONWebKey{Key: toolKey, KeyID: "tool-key", Algorithm: "RS256"},
	}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	signAssertion := func(jti string) string {
		now := time.Now()
		token, err := jwt.Signed(signer).Claims(map[string]any{
			"iss": "adv-client", "sub": "adv-client", "aud": "http://localhost:8080",
			"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "jti": jti,
		}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	requestToken := func(scope, assertion string) (int, map[string]any) {
		resp, err := http.PostForm(server.URL+"/api/v1/lti/token", url.Values{
			"grant_type":            {"client_credentials"},
			"client_id":             {"adv-client"},
			"scope":                 {scope},
			"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
			"client_assertion":      {assertion},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var payload map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&payload)
		return resp.StatusCode, payload
	}
	const (
		nrpsScope = "https://purl.imsglobal.org/spec/lti-nrps/scope/contextmembership.readonly"
		agsList   = "https://purl.imsglobal.org/spec/lti-ags/scope/lineitem"
		agsScore  = "https://purl.imsglobal.org/spec/lti-ags/scope/score"
	)
	status, tokenBody := requestToken(nrpsScope+" "+agsList+" "+agsScore, signAssertion("jti-1"))
	if status != http.StatusOK || tokenBody["access_token"] == "" {
		t.Fatalf("token request failed: %d %+v", status, tokenBody)
	}
	accessToken, _ := tokenBody["access_token"].(string)
	getWithToken := func(path string) (int, []byte) {
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}
	status, raw := getWithToken("/api/v1/lti/nrps/memberships?context_id=" + courseID)
	if status != http.StatusOK {
		t.Fatalf("NRPS status=%d body=%s", status, raw)
	}
	var nrps struct {
		Context map[string]any   `json:"context"`
		Members []map[string]any `json:"members"`
	}
	if err := json.Unmarshal(raw, &nrps); err != nil {
		t.Fatal(err)
	}
	if nrps.Context["id"] != courseID || len(nrps.Members) != 1 || nrps.Members[0]["user_id"] != bobID ||
		nrps.Members[0]["email"] != "bob@example.com" {
		t.Fatalf("unexpected NRPS response: %s", raw)
	}
	status, raw = getWithToken("/api/v1/lti/ags/lineitems?course_id=" + courseID)
	if status != http.StatusOK {
		t.Fatalf("AGS lineitems status=%d body=%s", status, raw)
	}
	var lineItems []map[string]any
	if err := json.Unmarshal(raw, &lineItems); err != nil || len(lineItems) != 1 || lineItems[0]["label"] != "Lab" ||
		lineItems[0]["scoreMaximum"] != float64(20) {
		t.Fatalf("unexpected AGS lineitems: %s", raw)
	}
	scoreBody, _ := json.Marshal(map[string]any{
		"userId": bobID, "scoreGiven": 18, "scoreMaximum": 20, "comment": "LTI score",
	})
	scoreReq, err := http.NewRequest(http.MethodPost,
		server.URL+"/api/v1/lti/ags/lineitems/assignment:"+assignmentID+"/scores", bytes.NewReader(scoreBody))
	if err != nil {
		t.Fatal(err)
	}
	scoreReq.Header.Set("Authorization", "Bearer "+accessToken)
	scoreReq.Header.Set("Content-Type", "application/json")
	scoreResp, err := http.DefaultClient.Do(scoreReq)
	if err != nil {
		t.Fatal(err)
	}
	scoreRaw, _ := io.ReadAll(scoreResp.Body)
	_ = scoreResp.Body.Close()
	if scoreResp.StatusCode != http.StatusOK {
		t.Fatalf("AGS score status=%d body=%s", scoreResp.StatusCode, scoreRaw)
	}
	detail := alice.get("/api/v1/assignments/" + assignmentID)
	expectStatus(t, detail, http.StatusOK)
	submissions, _ := detail.data["submissions"].([]any)
	if len(submissions) != 1 || submissions[0].(map[string]any)["grade"] != float64(18) {
		t.Fatalf("AGS grade not applied: %s", detail.raw)
	}
	// NRPS-only token cannot read AGS line items.
	status, nrpsOnly := requestToken(nrpsScope, signAssertion("jti-2"))
	if status != http.StatusOK {
		t.Fatalf("nrps token status=%d %+v", status, nrpsOnly)
	}
	onlyToken, _ := nrpsOnly["access_token"].(string)
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/v1/lti/ags/lineitems?course_id="+courseID, nil)
	req.Header.Set("Authorization", "Bearer "+onlyToken)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("expected insufficient_scope 403, got %d", resp2.StatusCode)
	}
	// Invalid signature is rejected.
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	otherSigner, _ := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.RS256,
		Key:       jose.JSONWebKey{Key: otherKey, KeyID: "tool-key", Algorithm: "RS256"},
	}, (&jose.SignerOptions{}).WithType("JWT"))
	now := time.Now()
	otherToken, _ := jwt.Signed(otherSigner).Claims(map[string]any{
		"iss": "adv-client", "sub": "adv-client", "aud": "http://localhost:8080",
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "jti": "jti-3",
	}).Serialize()
	if status, _ := requestToken(nrpsScope, otherToken); status != http.StatusUnauthorized {
		t.Fatalf("expected invalid signature 401, got %d", status)
	}
}

func TestLTIDeepLinkingFlow(t *testing.T) {
	toolKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwk := jose.JSONWebKey{Key: &toolKey.PublicKey, KeyID: "deep-key", Algorithm: "RS256", Use: "sig"}
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []jose.JSONWebKey{jwk}})
	}))
	defer jwksServer.Close()
	server, _ := newTestServer(t)
	alice := newTestClient(t, server.URL)
	reg := alice.post("/api/v1/auth/register", map[string]any{
		"email": "alice@example.com", "password": "password123", "display_name": "Alice",
	})
	expectStatus(t, reg, http.StatusCreated)
	alice.setCSRF(reg)
	aliceID, _ := alice.get("/api/v1/auth/me").data["user"].(map[string]any)["id"].(string)
	course := alice.post("/api/v1/courses", map[string]any{"title": "Deep Course"})
	expectStatus(t, course, http.StatusCreated)
	courseID, _ := course.data["id"].(string)
	bob := newTestClient(t, server.URL)
	regBob := bob.post("/api/v1/auth/register", map[string]any{
		"email": "bob@example.com", "password": "password123", "display_name": "Bob",
	})
	expectStatus(t, regBob, http.StatusCreated)
	bob.setCSRF(regBob)
	bobID, _ := bob.get("/api/v1/auth/me").data["user"].(map[string]any)["id"].(string)
	expectStatus(t, alice.post("/api/v1/courses/"+courseID+"/enrolments", map[string]any{
		"email": "bob@example.com", "role": "student",
	}), http.StatusCreated)
	tool := alice.post("/api/v1/admin/lti-tools", map[string]any{
		"name": "Deep Tool", "client_id": "deep-client", "deployment_id": "deep-deploy",
		"initiate_login_url": "https://tool.example.com/lti/login",
		"launch_url":         "https://tool.example.com/lti/launch",
		"jwks_url":           jwksServer.URL + "/keys",
	})
	expectStatus(t, tool, http.StatusCreated)
	toolID, _ := tool.data["id"].(string)

	noRedirect := *alice.client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	startReq, _ := http.NewRequest(http.MethodGet, server.URL+"/api/v1/lti/tools/"+toolID+"/deep-link?course_id="+courseID, nil)
	startResp, err := noRedirect.Do(startReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusFound {
		t.Fatalf("start deep link status = %d", startResp.StatusCode)
	}
	initLocation, _ := url.Parse(startResp.Header.Get("Location"))
	messageHint := initLocation.Query().Get("lti_message_hint")
	if !strings.HasPrefix(messageHint, "deep:") {
		t.Fatalf("unexpected deep link message hint: %q", messageHint)
	}
	deepToken := strings.TrimPrefix(messageHint, "deep:")
	authorizeParams := url.Values{}
	authorizeParams.Set("client_id", "deep-client")
	authorizeParams.Set("redirect_uri", "https://tool.example.com/lti/launch")
	authorizeParams.Set("state", "state-dl")
	authorizeParams.Set("nonce", "nonce-dl")
	authorizeParams.Set("lti_message_hint", messageHint)
	authorizeParams.Set("login_hint", aliceID)
	authorizeParams.Set("response_mode", "form_post")
	authorizeParams.Set("response_type", "id_token")
	authorizeResp := alice.get("/api/v1/lti/authorize?" + authorizeParams.Encode())
	expectStatus(t, authorizeResp, http.StatusOK)
	idTokenPattern := regexp.MustCompile(`name="id_token" value="([^"]+)"`)
	match := idTokenPattern.FindStringSubmatch(string(authorizeResp.raw))
	if len(match) != 2 {
		t.Fatalf("missing id_token in authorize HTML: %s", authorizeResp.raw)
	}
	parsedPlatformToken, err := jwt.ParseSigned(match[1], []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		t.Fatal(err)
	}
	var platformClaims map[string]any
	if err := parsedPlatformToken.UnsafeClaimsWithoutVerification(&platformClaims); err != nil {
		t.Fatal(err)
	}
	if platformClaims["https://purl.imsglobal.org/spec/lti/claim/message_type"] != "LtiDeepLinkingRequest" {
		t.Fatalf("unexpected message type: %+v", platformClaims)
	}
	settings, _ := platformClaims["https://purl.imsglobal.org/spec/lti-dl/claim/deep_linking_settings"].(map[string]any)
	if settings["data"] != deepToken || !strings.HasSuffix(settings["deep_link_return_url"].(string), "/api/v1/lti/deep-link/return") {
		t.Fatalf("unexpected deep linking settings: %+v", settings)
	}

	responseSigner, err := jose.NewSigner(jose.SigningKey{
		Algorithm: jose.RS256,
		Key:       jose.JSONWebKey{Key: toolKey, KeyID: "deep-key", Algorithm: "RS256"},
	}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	responseToken, err := jwt.Signed(responseSigner).Claims(map[string]any{
		"iss": "deep-client", "sub": "deep-client", "aud": "http://localhost:8080",
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"https://purl.imsglobal.org/spec/lti/claim/deployment_id": "deep-deploy",
		"https://purl.imsglobal.org/spec/lti/claim/message_type":  "LtiDeepLinkingResponse",
		"https://purl.imsglobal.org/spec/lti/claim/version":       "1.3.0",
		"https://purl.imsglobal.org/spec/lti-dl/claim/data":       deepToken,
		"https://purl.imsglobal.org/spec/lti-dl/claim/content_items": []map[string]any{{
			"type": "ltiResourceLink", "title": "Chosen Lab",
			"url": "https://tool.example.com/content/chosen", "custom": map[string]any{"chapter": "2"},
		}},
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	returnReq, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/lti/deep-link/return", strings.NewReader(url.Values{"JWT": {responseToken}}.Encode()))
	returnReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	returnReq.Header.Set("Accept", "application/json")
	returnResp, err := http.DefaultClient.Do(returnReq)
	if err != nil {
		t.Fatal(err)
	}
	returnRaw, _ := io.ReadAll(returnResp.Body)
	_ = returnResp.Body.Close()
	if returnResp.StatusCode != http.StatusCreated {
		t.Fatalf("deep link return status=%d body=%s", returnResp.StatusCode, returnRaw)
	}
	var returned struct {
		CourseID  string `json:"course_id"`
		DeepLinks []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			URL   string `json:"url"`
		} `json:"deep_links"`
	}
	if err := json.Unmarshal(returnRaw, &returned); err != nil {
		t.Fatal(err)
	}
	if returned.CourseID != courseID || len(returned.DeepLinks) != 1 || returned.DeepLinks[0].Title != "Chosen Lab" {
		t.Fatalf("unexpected deep link response: %s", returnRaw)
	}
	deepLinkID := returned.DeepLinks[0].ID

	list := bob.get("/api/v1/courses/" + courseID + "/lti/deep-links")
	expectStatus(t, list, http.StatusOK)
	if links, _ := list.data["deep_links"].([]any); len(links) != 1 {
		t.Fatalf("unexpected deep link list: %s", list.raw)
	}
	launchNoRedirect := *bob.client
	launchNoRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	launchReq, _ := http.NewRequest(http.MethodGet, server.URL+"/api/v1/lti/deep-links/"+deepLinkID+"/launch", nil)
	launchResp, err := launchNoRedirect.Do(launchReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = launchResp.Body.Close()
	if launchResp.StatusCode != http.StatusFound {
		t.Fatalf("deep link launch status = %d", launchResp.StatusCode)
	}
	launchURL, _ := url.Parse(launchResp.Header.Get("Location"))
	linkHint := launchURL.Query().Get("lti_message_hint")
	if linkHint != "link:"+deepLinkID {
		t.Fatalf("unexpected link message hint: %q", linkHint)
	}
	linkParams := url.Values{}
	linkParams.Set("client_id", "deep-client")
	linkParams.Set("redirect_uri", "https://tool.example.com/content/chosen")
	linkParams.Set("state", "state-link")
	linkParams.Set("nonce", "nonce-link")
	linkParams.Set("lti_message_hint", linkHint)
	linkParams.Set("login_hint", bobID)
	linkParams.Set("response_mode", "form_post")
	linkParams.Set("response_type", "id_token")
	linkAuthorize := bob.get("/api/v1/lti/authorize?" + linkParams.Encode())
	expectStatus(t, linkAuthorize, http.StatusOK)
	linkMatch := idTokenPattern.FindStringSubmatch(string(linkAuthorize.raw))
	if len(linkMatch) != 2 {
		t.Fatalf("missing link id_token: %s", linkAuthorize.raw)
	}
	linkToken, _ := jwt.ParseSigned(linkMatch[1], []jose.SignatureAlgorithm{jose.RS256})
	var linkClaims map[string]any
	if err := linkToken.UnsafeClaimsWithoutVerification(&linkClaims); err != nil {
		t.Fatal(err)
	}
	if linkClaims["https://purl.imsglobal.org/spec/lti/claim/target_link_uri"] != "https://tool.example.com/content/chosen" {
		t.Fatalf("unexpected link target: %+v", linkClaims)
	}
	resourceLink, _ := linkClaims["https://purl.imsglobal.org/spec/lti/claim/resource_link"].(map[string]any)
	customClaim, _ := linkClaims["https://purl.imsglobal.org/spec/lti/claim/custom"].(map[string]any)
	if resourceLink["title"] != "Chosen Lab" || customClaim["chapter"] != "2" {
		t.Fatalf("unexpected resource link/custom claims: %+v", linkClaims)
	}
	// Invalid deep linking response gets 401.
	badReq, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/lti/deep-link/return", strings.NewReader("JWT=invalid"))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalid deep link response status = %d", badResp.StatusCode)
	}
}

func ptr(s string) *string { return &s }
