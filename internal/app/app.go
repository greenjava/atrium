// Package app wires platform infrastructure and feature modules together.
package app

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jwaechter/atrium/internal/modules/announcements"
	"github.com/jwaechter/atrium/internal/modules/assignments"
	"github.com/jwaechter/atrium/internal/modules/audit"
	backupmod "github.com/jwaechter/atrium/internal/modules/backup"
	"github.com/jwaechter/atrium/internal/modules/calendar"
	"github.com/jwaechter/atrium/internal/modules/completion"
	"github.com/jwaechter/atrium/internal/modules/courses"
	"github.com/jwaechter/atrium/internal/modules/files"
	"github.com/jwaechter/atrium/internal/modules/forums"
	"github.com/jwaechter/atrium/internal/modules/gradebook"
	"github.com/jwaechter/atrium/internal/modules/groups"
	"github.com/jwaechter/atrium/internal/modules/identity"
	"github.com/jwaechter/atrium/internal/modules/jobs"
	"github.com/jwaechter/atrium/internal/modules/lti"
	"github.com/jwaechter/atrium/internal/modules/notifications"
	"github.com/jwaechter/atrium/internal/modules/orgs"
	pluginsmod "github.com/jwaechter/atrium/internal/modules/plugins"
	"github.com/jwaechter/atrium/internal/modules/quizzes"
	"github.com/jwaechter/atrium/internal/modules/reports"
	"github.com/jwaechter/atrium/internal/modules/scim"
	"github.com/jwaechter/atrium/internal/modules/scorm"
	searchmod "github.com/jwaechter/atrium/internal/modules/search"
	"github.com/jwaechter/atrium/internal/modules/webhooks"
	platformaudit "github.com/jwaechter/atrium/internal/platform/audit"
	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/backup"
	"github.com/jwaechter/atrium/internal/platform/config"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/directory"
	"github.com/jwaechter/atrium/internal/platform/filestore"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
	"github.com/jwaechter/atrium/internal/platform/mailer"
	"github.com/jwaechter/atrium/internal/platform/module"
	"github.com/jwaechter/atrium/internal/platform/plugin"
	"github.com/jwaechter/atrium/internal/platform/version"
	"github.com/jwaechter/atrium/web"
)

// App holds the wired application.
type App struct {
	Handler          http.Handler
	DB               *database.DB
	Registry         *module.Registry
	Jobs             *jobs.Service
	cfg              config.Config
	logger           *slog.Logger
	identitySvc      *identity.Service
	orgsSvc          *orgs.Service
	coursesSvc       *courses.Service
	assignmentsSvc   *assignments.Service
	quizzesSvc       *quizzes.Service
	scormSvc         *scorm.Service
	filesSvc         *files.Service
	notificationsSvc *notifications.Service
	webhooksSvc      *webhooks.Service
	auditSvc         *audit.Service
	pluginRuntime    *plugin.Runtime
	fileStore        backup.Store
	stopJobs         func()
}

// New opens the database, applies migrations and builds the HTTP handler.
func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*App, error) {
	return NewWithMailer(ctx, cfg, logger, nil)
}

// NewWithMailer is New with an explicit mailer (useful for tests).
func NewWithMailer(ctx context.Context, cfg config.Config, logger *slog.Logger, mailClient mailer.Mailer) (*App, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if mailClient == nil {
		if cfg.SMTPHost != "" {
			smtpMailer, err := mailer.NewSMTP(mailer.SMTPOptions{
				Host: cfg.SMTPHost, Port: cfg.SMTPPort,
				Username: cfg.SMTPUsername, Password: cfg.SMTPPassword, From: cfg.SMTPFrom,
			})
			if err != nil {
				return nil, err
			}
			mailClient = smtpMailer
		} else {
			mailClient = mailer.NewLog(logger)
		}
	}
	db, err := database.OpenWithOptions(ctx, cfg.DBDriver, cfg.DBDSN, database.Options{
		MaxOpenConns:    cfg.DBMaxOpenConns,
		MaxIdleConns:    cfg.DBMaxIdleConns,
		ConnMaxLifetime: cfg.DBConnMaxLifetime,
		ConnMaxIdleTime: cfg.DBConnMaxIdleTime,
	})
	if err != nil {
		return nil, err
	}

	registry := module.NewRegistry()
	for _, manifest := range []module.Manifest{
		orgs.Manifest(),
		identity.Manifest(),
		audit.Manifest(),
		courses.Manifest(),
		announcements.Manifest(),
		assignments.Manifest(),
		quizzes.Manifest(),
		gradebook.Manifest(),
		groups.Manifest(),
		forums.Manifest(),
		calendar.Manifest(),
		jobs.Manifest(),
		backupmod.Manifest(),
		reports.Manifest(),
		scorm.Manifest(),
		lti.Manifest(),
		notifications.Manifest(),
		files.Manifest(),
		completion.Manifest(),
		scim.Manifest(),
		webhooks.Manifest(),
		pluginsmod.Manifest(),
		searchmod.Manifest(),
	} {
		if err := registry.Register(manifest); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if err := registry.Validate(); err != nil {
		_ = db.Close()
		return nil, err
	}

	migrations := make([]database.Migration, 0, 7)
	migrations = append(migrations, orgs.Migrations()...)
	migrations = append(migrations, identity.Migrations()...)
	migrations = append(migrations, audit.Migrations()...)
	migrations = append(migrations, courses.Migrations()...)
	migrations = append(migrations, announcements.Migrations()...)
	migrations = append(migrations, assignments.Migrations()...)
	migrations = append(migrations, quizzes.Migrations()...)
	migrations = append(migrations, gradebook.Migrations()...)
	migrations = append(migrations, groups.Migrations()...)
	migrations = append(migrations, forums.Migrations()...)
	migrations = append(migrations, calendar.Migrations()...)
	migrations = append(migrations, jobs.Migrations()...)
	migrations = append(migrations, scorm.Migrations()...)
	migrations = append(migrations, lti.Migrations()...)
	migrations = append(migrations, notifications.Migrations()...)
	migrations = append(migrations, files.Migrations()...)
	migrations = append(migrations, completion.Migrations()...)
	migrations = append(migrations, webhooks.Migrations()...)
	migrations = append(migrations, pluginsmod.Migrations()...)
	if err := database.Migrate(ctx, db, migrations); err != nil {
		_ = db.Close()
		return nil, err
	}

	pluginRuntime, err := plugin.Load(ctx, plugin.Options{
		Dir:              cfg.PluginsDir,
		DataDir:          cfg.PluginDataDir,
		Timeout:          cfg.PluginTimeout,
		Logger:           logger,
		TrustedKeys:      cfg.PluginTrustedKeys,
		RequireSignature: cfg.PluginSignaturePolicy == "require",
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	var fileStore courses.FileStore
	if cfg.FilesDriver == "s3" {
		s3Store, err := filestore.NewS3(ctx, filestore.S3Options{
			Bucket:          cfg.S3Bucket,
			Region:          cfg.S3Region,
			Endpoint:        cfg.S3Endpoint,
			Prefix:          cfg.S3Prefix,
			AccessKeyID:     cfg.S3AccessKeyID,
			SecretAccessKey: cfg.S3SecretKey,
			PathStyle:       cfg.S3PathStyle,
		})
		if err != nil {
			_ = pluginRuntime.Close(context.WithoutCancel(ctx))
			_ = db.Close()
			return nil, err
		}
		fileStore = s3Store
	} else {
		localStore, err := filestore.New(cfg.FilesDir)
		if err != nil {
			_ = pluginRuntime.Close(context.WithoutCancel(ctx))
			_ = db.Close()
			return nil, err
		}
		fileStore = localStore
	}

	auditSvc := audit.NewService(db)
	pluginsSvc := pluginsmod.NewService(db, pluginRuntime, auditSvc)
	pluginsSvc.SetLogger(logger)
	if err := pluginsSvc.Load(ctx); err != nil {
		_ = pluginRuntime.Close(context.WithoutCancel(ctx))
		_ = db.Close()
		return nil, err
	}
	recorder := &eventRecorder{audit: auditSvc, plugins: pluginRuntime, logger: logger}
	webhooksSvc := webhooks.NewService(db, recorder)
	recorder.webhooks = webhooksSvc
	orgsSvc := orgs.NewService(db, recorder)
	identitySvc := identity.NewService(db, orgsSvc, cfg.BcryptCost, cfg.SessionTTL, recorder, mailClient, cfg.PublicURL)
	var oidcHandler *identity.OIDCHandler
	if cfg.OIDCIssuer != "" {
		oidcHandler, err = identity.NewOIDCHandler(ctx, identitySvc, identity.OIDCOptions{
			Issuer: cfg.OIDCIssuer, ClientID: cfg.OIDCClientID, ClientSecret: cfg.OIDCClientSecret,
			RedirectURL: cfg.OIDCRedirectURL,
		}, cfg.PublicURL, cfg.CookieSecure, cfg.SessionTTL)
		if err != nil {
			_ = pluginRuntime.Close(context.WithoutCancel(ctx))
			_ = db.Close()
			return nil, err
		}
	}
	samlHandler, err := newSAMLHandler(ctx, cfg, identitySvc)
	if err != nil {
		_ = pluginRuntime.Close(context.WithoutCancel(ctx))
		_ = db.Close()
		return nil, err
	}
	coursesSvc := courses.NewService(db, identitySvc, orgsSvc, recorder, fileStore, courses.ImageOptions{
		MaxDimension:       cfg.ImageMaxDim,
		ThumbnailDimension: cfg.ImageThumbDim,
	})
	pluginsSvc.SetCourseAccess(coursesSvc)
	announcementsSvc := announcements.NewService(db, coursesSvc, identitySvc, recorder)
	assignmentsSvc := assignments.NewService(db, coursesSvc, identitySvc, recorder, fileStore)
	coursesSvc.SetBeforeDelete(assignmentsSvc.CleanupCourseFiles)
	quizzesSvc := quizzes.NewService(db, coursesSvc, identitySvc, recorder)
	quizzesSvc.SetFileStore(fileStore)
	coursesSvc.SetBeforeDelete(quizzesSvc.CleanupCourseFiles)
	gradebookSvc := gradebook.NewService(
		db, coursesSvc, gradebookRoster{coursesSvc},
		assignmentGradeSource{assignmentsSvc}, quizGradeSource{quizzesSvc}, recorder,
	)
	groupsSvc := groups.NewService(db, coursesSvc, orgsSvc, coursesSvc, recorder)
	coursesSvc.SetCohortDirectory(groupsSvc)
	assignmentsSvc.SetGroupAccess(groupsSvc)
	quizzesSvc.SetGroupAccess(groupsSvc)
	forumsSvc := forums.NewService(db, coursesSvc, identitySvc, recorder)
	forumsSvc.SetGroupAccess(groupsSvc)
	calendarSvc := calendar.NewService(db, coursesSvc,
		assignmentDeadlineSource{assignmentsSvc}, quizDeadlineSource{quizzesSvc}, recorder,
	)
	scormSvc := scorm.NewService(db, coursesSvc, fileStore, recorder)
	coursesSvc.SetBeforeDelete(scormSvc.CleanupCourseFiles)
	filesSvc := files.NewService(db, coursesSvc, identitySvc, fileStore, recorder)
	coursesSvc.SetBeforeDelete(filesSvc.CleanupCourseFiles)
	reportsSvc := reports.NewService(coursesSvc, courseReportSource{
		courses: coursesSvc, gradebook: gradebookSvc, assignments: assignmentsSvc, quizzes: quizzesSvc,
	}, recorder)
	ltiSvc := lti.NewService(db, coursesSvc, recorder, cfg.PublicURL)
	ltiSvc.SetAdvantageSources(
		ltiMembershipSource{courses: coursesSvc},
		ltiLineItemSource{courses: coursesSvc, assignments: assignmentsSvc},
	)
	notificationsSvc := notifications.NewService(db, identitySvc, mailClient, recorder, logger)
	notifier := notificationAdapter{svc: notificationsSvc, courses: coursesSvc}
	announcementsSvc.SetNotifier(notifier)
	assignmentsSvc.SetNotifier(notifier)
	quizzesSvc.SetNotifier(notifier)
	forumsSvc.SetNotifier(notifier)
	completionSvc := completion.NewService(db, coursesSvc, courseCompletionSource{
		courses: coursesSvc, assignments: assignmentsSvc, quizzes: quizzesSvc, gradebook: gradebookSvc,
	}, recorder, notifier)
	searchSvc := searchmod.NewService(
		coursesSvc, announcementsSvc, assignmentsSvc, quizzesSvc,
		forumsSvc, filesSvc, calendarSvc, scormSvc,
	)

	a := &App{
		DB:               db,
		Registry:         registry,
		cfg:              cfg,
		logger:           logger,
		identitySvc:      identitySvc,
		orgsSvc:          orgsSvc,
		coursesSvc:       coursesSvc,
		assignmentsSvc:   assignmentsSvc,
		quizzesSvc:       quizzesSvc,
		scormSvc:         scormSvc,
		filesSvc:         filesSvc,
		notificationsSvc: notificationsSvc,
		webhooksSvc:      webhooksSvc,
		auditSvc:         auditSvc,
		pluginRuntime:    pluginRuntime,
		fileStore:        fileStore,
	}
	cleanup := func() {
		_ = pluginRuntime.Close(context.WithoutCancel(ctx))
		_ = db.Close()
	}
	jobsSvc := jobs.NewService(db, logger)
	a.Jobs = jobsSvc
	if err := a.configureJobs(ctx, jobsSvc); err != nil {
		cleanup()
		return nil, err
	}

	identityHandler := identity.NewHandler(identitySvc, cfg.SessionTTL, cfg.CookieSecure)
	orgsHandler := orgs.NewHandler(orgsSvc, identitySvc, mailClient, cfg.PublicURL)
	coursesHandler := courses.NewHandler(coursesSvc)
	auditHandler := audit.NewHandler(auditSvc)
	pluginsHandler := pluginsmod.NewHandler(pluginsSvc)
	announcementsHandler := announcements.NewHandler(announcementsSvc)
	assignmentsHandler := assignments.NewHandler(assignmentsSvc)
	quizzesHandler := quizzes.NewHandler(quizzesSvc)
	gradebookHandler := gradebook.NewHandler(gradebookSvc)
	groupsHandler := groups.NewHandler(groupsSvc)
	forumsHandler := forums.NewHandler(forumsSvc)
	calendarHandler := calendar.NewHandler(calendarSvc)
	jobsHandler := jobs.NewHandler(jobsSvc)
	backupHandler := backupmod.NewHandler(a)
	reportsHandler := reports.NewHandler(reportsSvc)
	scormHandler := scorm.NewHandler(scormSvc)
	ltiHandler := lti.NewHandler(ltiSvc)
	notificationsHandler := notifications.NewHandler(notificationsSvc)
	scimSvc := scim.NewService(scimDirectory{identity: identitySvc, orgs: orgsSvc}, scimGroupDirectory{groups: groupsSvc})
	scimHandler := scim.NewHandler(scimSvc)
	filesHandler := files.NewHandler(filesSvc)
	completionHandler := completion.NewHandler(completionSvc)
	webhooksHandler := webhooks.NewHandler(webhooksSvc)
	searchHandler := searchmod.NewHandler(searchSvc)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /api/v1/meta", a.meta)
	identityHandler.RegisterPublicRoutes(mux)
	identityHandler.RegisterProtectedRoutes(mux, a.requireAuth)
	providerInfo := identity.ProviderInfo{OIDCEnabled: false, SAMLEnabled: false}
	if oidcHandler != nil {
		oidcHandler.RegisterRoutes(mux)
		providerInfo.OIDCEnabled = true
		providerInfo.OIDCLabel = cfg.OIDCLabel
		providerInfo.OIDCLogin = "/api/v1/auth/oidc/login"
	}
	if samlHandler != nil {
		samlHandler.RegisterRoutes(mux)
		providerInfo.SAMLEnabled = true
		providerInfo.SAMLLabel = cfg.SAMLLabel
		providerInfo.SAMLLogin = "/api/v1/auth/saml/login"
	}
	identity.RegisterProviderRoute(mux, providerInfo)
	orgsHandler.RegisterRoutes(mux, a.requireAuth)
	coursesHandler.RegisterRoutes(mux, a.requireAuth)
	auditHandler.RegisterRoutes(mux, a.requireAuth)
	pluginsHandler.RegisterRoutes(mux, a.requireAuth)
	announcementsHandler.RegisterRoutes(mux, a.requireAuth)
	assignmentsHandler.RegisterRoutes(mux, a.requireAuth)
	quizzesHandler.RegisterRoutes(mux, a.requireAuth)
	gradebookHandler.RegisterRoutes(mux, a.requireAuth)
	groupsHandler.RegisterRoutes(mux, a.requireAuth)
	forumsHandler.RegisterRoutes(mux, a.requireAuth)
	calendarHandler.RegisterRoutes(mux, a.requireAuth)
	jobsHandler.RegisterRoutes(mux, a.requireAuth)
	backupHandler.RegisterRoutes(mux, a.requireAuth)
	reportsHandler.RegisterRoutes(mux, a.requireAuth)
	scormHandler.RegisterRoutes(mux, a.requireAuth)
	ltiHandler.RegisterRoutes(mux, a.requireAuth)
	notificationsHandler.RegisterRoutes(mux, a.requireAuth)
	filesHandler.RegisterRoutes(mux, a.requireAuth)
	completionHandler.RegisterRoutes(mux, a.requireAuth)
	scimHandler.RegisterRoutes(mux, cfg.ScimToken)
	webhooksHandler.RegisterRoutes(mux, a.requireAuth)
	searchHandler.RegisterRoutes(mux, a.requireAuth)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		httpapi.NotFound(w, "not_found", "Endpoint not found")
	})
	mux.Handle("/", web.Handler())

	a.Handler = httpapi.Chain(mux,
		httpapi.RequestID,
		httpapi.Logging(logger),
		httpapi.Recoverer(logger),
		httpapi.SecurityHeaders,
	)
	limiter := httpapi.NewRateLimiter(cfg.AuthRateLimit, time.Minute)
	a.Handler = httpapi.RateLimitMiddleware(limiter, cfg.TrustProxy, a.Handler)
	a.stopJobs = jobsSvc.Start(ctx, cfg.JobsPollInterval)
	return a, nil
}

func newSAMLHandler(ctx context.Context, cfg config.Config, svc *identity.Service) (*identity.SAMLHandler, error) {
	if cfg.SAMLIDPMetadata == "" {
		return nil, nil
	}
	return identity.NewSAMLHandler(ctx, svc, identity.SAMLOptions{
		IDPMetadata: cfg.SAMLIDPMetadata, KeyFile: cfg.SAMLKeyFile, CertFile: cfg.SAMLCertFile,
	}, cfg.PublicURL, cfg.CookieSecure, cfg.SessionTTL)
}

// Close releases plugins, background workers and database resources held by
// the app.
func (a *App) Close() error {
	if a.stopJobs != nil {
		a.stopJobs()
		a.stopJobs = nil
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pluginErr := a.pluginRuntime.Close(closeCtx)
	dbErr := a.DB.Close()
	if pluginErr != nil {
		return pluginErr
	}
	return dbErr
}

type eventRecorder struct {
	audit    platformaudit.Recorder
	plugins  *plugin.Runtime
	webhooks *webhooks.Service
	logger   *slog.Logger
}

// Record persists the audit event and forwards it to subscribed plugins.
// Plugin failures are logged and never fail the originating action.
func (r *eventRecorder) Record(ctx context.Context, event platformaudit.Event) error {
	err := r.audit.Record(ctx, event)
	if pluginErr := r.plugins.DispatchEvent(ctx, event); pluginErr != nil {
		r.logger.Warn("plugin event dispatch failed", "action", event.Action, "error", pluginErr)
	}
	if r.webhooks != nil {
		if hookErr := r.webhooks.HandleEvent(ctx, event); hookErr != nil {
			r.logger.Warn("webhook event enqueue failed", "action", event.Action, "error", hookErr)
		}
	}
	return err
}

// CreateAdmin creates an account if needed and makes it an organization owner.
func (a *App) CreateAdmin(ctx context.Context, email, password, displayName string) error {
	ref, err := a.identitySvc.FindByEmail(ctx, email)
	if err != nil {
		if !errors.Is(err, directory.ErrUserNotFound) {
			return err
		}
		session, regErr := a.identitySvc.Register(ctx, identity.RegisterInput{
			Email: email, Password: password, DisplayName: displayName,
		})
		if regErr != nil {
			if !errors.Is(regErr, identity.ErrEmailTaken) {
				return regErr
			}
			ref, err = a.identitySvc.FindByEmail(ctx, email)
			if err != nil {
				return err
			}
		} else {
			ref = directory.UserRef{
				ID:          session.User.ID,
				Email:       session.User.Email,
				DisplayName: session.User.DisplayName,
			}
		}
	}
	return a.orgsSvc.EnsureOwner(ctx, ref.ID)
}

func (a *App) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.DB.PingContext(ctx); err != nil {
		httpapi.WriteError(w, http.StatusServiceUnavailable, "unavailable", "Database unavailable", nil)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": version.Version,
	})
}

func (a *App) meta(w http.ResponseWriter, r *http.Request) {
	httpapi.JSON(w, http.StatusOK, map[string]any{
		"name":    "Atrium",
		"version": version.Version,
		"modules": a.Registry.All(),
	})
}

func (a *App) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(identity.SessionCookieName)
		if err != nil || cookie.Value == "" {
			httpapi.Unauthorized(w, "auth.required", "Authentication required")
			return
		}
		session, err := a.identitySvc.Authenticate(r.Context(), cookie.Value)
		if err != nil {
			httpapi.Unauthorized(w, "auth.invalid_session", "Session is invalid or expired")
			return
		}
		membership, err := a.orgsSvc.MembershipForUser(r.Context(), session.User.ID)
		if err != nil {
			httpapi.Unauthorized(w, "auth.invalid_session", "Session is invalid or expired")
			return
		}
		principal := auth.Principal{
			UserID:      session.User.ID,
			OrgID:       membership.OrgID,
			Email:       session.User.Email,
			DisplayName: session.User.DisplayName,
			Role:        membership.Role,
			CSRFToken:   session.CSRFToken,
		}
		if isMutating(r.Method) && !validCSRF(r, principal.CSRFToken) {
			httpapi.Forbidden(w, "csrf.invalid", "Missing or invalid CSRF token")
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.With(r.Context(), principal)))
	})
}

func isMutating(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func validCSRF(r *http.Request, expected string) bool {
	provided := r.Header.Get("X-CSRF-Token")
	if provided == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}
