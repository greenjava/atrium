# Atrium

Atrium is a lightweight, modular learning management system for small
organizations (schools, associations, universities, independent teachers).
It is designed to be easy to self-host as a single Go binary.

The first milestone implements the core platform:

- user accounts, cookie sessions, CSRF protection and bcrypt passwords;
- password reset by email, member invitations and transactional emails (SMTP or log mailer);
- TOTP two-factor authentication, OpenID Connect and SAML 2.0 single sign-on, per-IP auth rate limiting and SCIM 2.0 user/group provisioning;
- one organization with owner / teacher / student roles and a capability matrix;
- courses, sections, enrolments by email, page, URL and uploaded image resources;
- course announcements and assignments with text submissions, file attachments, grades and feedback;
- general course file uploads and downloads with typed limits and backup integration;
- a course gradebook aggregating assignment grades, best quiz scores and manual grade items, with optional weighted categories;
- Markdown (GFM) rendering for page resources, announcements and assignment instructions;
- cohorts, course groups, bulk cohort enrolment and group restrictions for assignments, quizzes and forums;
- course discussion forums and a calendar aggregating manual events with assignment/quiz deadlines;
- question bank with multiple-choice and short-answer questions, optional question images, partial credit, pass scores, review modes and auto-graded attempts;
- course reports with per-student grade summaries, assignment/quiz activity metrics and CSV export;
- cross-module content search over accessible courses, resources, announcements, assignments, quizzes, discussions, files, calendar events and SCORM packages;
- SCORM package import, multi-SCO table-of-contents navigation, authenticated content serving and a SCORM 1.2/2004 runtime API with per-item CMI persistence, resume and attempt roll-up;
- LTI 1.3 tool registration, OIDC launch initiation, signed id_token launch, JWKS endpoint, launch UI, Deep Linking content selection, NRPS membership sync and AGS assignment line items/score passback;
- in-app notifications with unread badge, email delivery preferences, course activity
  notifications and hourly due-date reminders with deduplication;
- course completion criteria (assignments, quizzes, minimum grade) with progress
  tracking, persistent completion timestamps and completion notifications;
- signed outbound webhooks for domain events with filters, retries and delivery log;
- versioned backups of the database and stored files, owner backup download and
  safe CLI restore with automatic pre-restore snapshot;
- persistent background jobs with schedules, retries, recovery and automatic backups;
- a REST API (`/api/v1`) documented in [`api/openapi.yaml`](api/openapi.yaml);
- a React + TypeScript single-page application embedded in the binary, installable as a responsive mobile PWA with an offline app shell;
- English and French UI with a translation parity test;
- an audit trail and a domain event stream;
- sandboxed WebAssembly plugins (WASI/wazero) or out-of-process HTTP plugin
  sidecars with authenticated actions, event hooks, declarative UI widgets,
  administrator settings, live reload, Ed25519-signed bundles and an
  allowlisted outbound HTTP bridge, plus example plugins;
- an owner administration page for member roles, audit log, backup download, jobs, plugins and system info;
- SQLite by default, PostgreSQL as an optional driver;
- an explicit module registry and architecture boundary tests.

## Quick start

Requirements: Go 1.26+, Node.js 24+ (Node is only needed to build the frontend).

```bash
make setup
make build
./bin/atrium serve
```

Open <http://localhost:8080>. The first registered account becomes the
organization owner. You can also create an owner from the command line:

```bash
ATRIUM_DB_DSN=./atrium.db ./bin/atrium create-admin \
  -email admin@example.com -password 'change-me-please' -name 'Admin'
```

Optional example plugins can be installed by copying their directories into
`plugins/` before starting the server (see [Plugins](#plugins-webassembly)):

```bash
make demo-plugins
./bin/atrium plugins list
```

For development with hot reload:

```bash
# single command: starts the Go API on :8080 and Vite on :5173
make dev
```

Or in two terminals:

```bash
# terminal 1: API on :8080
make web-build && go run ./cmd/atrium serve

# terminal 2: Vite dev server on :5173 with /api proxy
cd web && npm run dev
```

Vite proxies `/api` to `http://localhost:8080`; the Go server must be running
for the frontend to work. Open <http://localhost:5173> during development.

The React application is built into `web/dist`, which is generated output and
therefore ignored by Git. The Go binary embeds that directory with `go:embed`,
so build the frontend first (`make web-build`, `make setup`, `make build` or
any Make test target) before running direct `go build` / `go test` commands or
`go run ./cmd/atrium serve` on a fresh checkout.

## Releases

Prebuilt archives for Linux, macOS and Windows, Linux `.deb`/`.rpm` packages,
per-user Windows `.msi` installers and a multi-architecture container image
(`ghcr.io/greenjava/atrium`) are published on
[GitHub Releases](https://github.com/greenjava/atrium/releases) from version
tags, with SHA-256 checksums. The container stores its database, uploads,
plugins and backups under `/data`:

```bash
docker run -d --name atrium -p 8080:8080 \
  -v atrium-data:/data ghcr.io/greenjava/atrium:latest
```

The Linux packages install a `systemd` unit (`atrium.service`) and default
configuration in `/etc/atrium/atrium.env`. See
[`CHANGELOG.md`](CHANGELOG.md) for changes and
[`docs/RELEASING.md`](docs/RELEASING.md) for the release process and artifact
verification steps.

## Desktop tray

`atrium-tray` runs the same embedded server with a system tray/menu bar icon
and menu actions to open Atrium, open the data folder, open the log file and
quit gracefully:

- Linux packages install `atrium-tray` with an application menu entry while
  keeping the systemd service available; Linux tray support follows the
  StatusNotifier/AppIndicator specification (GNOME needs an AppIndicator
  extension).
- Windows MSI installers add Start Menu and Desktop shortcuts to
  `atrium-tray.exe`, which runs without a console window.
- macOS archives contain an `Atrium.app` bundle with a menu bar icon
  (macOS 12 Monterey or newer).

By default the tray starts the server on `127.0.0.1:8080`, opens the web
interface in the default browser and stores its database, uploads, plugins and
backups in `~/.local/share/atrium` (Linux), `~/Library/Application Support/Atrium`
(macOS) or `%LOCALAPPDATA%\Atrium` (Windows). Pass `--no-browser` or set
`ATRIUM_TRAY_NO_BROWSER=1` to disable auto-opening, and use
`ATRIUM_DESKTOP_DATA_DIR` or the standard `ATRIUM_*` variables to override
paths. For local development, `make tray-build` builds `bin/atrium-tray`.

## Configuration

| Variable | Default | Description |
|---|---|---|
| `ATRIUM_ADDR` | `:8080` | Listen address |
| `ATRIUM_DB_DRIVER` | `sqlite` | `sqlite` or `postgres` |
| `ATRIUM_DB_DSN` | `atrium.db` | SQLite path or PostgreSQL DSN |
| `ATRIUM_DB_MAX_OPEN_CONNS` | `25` | PostgreSQL max open connections (SQLite is always 1) |
| `ATRIUM_DB_MAX_IDLE_CONNS` | `5` | PostgreSQL max idle connections |
| `ATRIUM_DB_CONN_MAX_LIFETIME_MINUTES` | `30` | Max connection lifetime |
| `ATRIUM_DB_CONN_MAX_IDLE_TIME_MINUTES` | `5` | Max connection idle time |
| `ATRIUM_BCRYPT_COST` | `12` | bcrypt cost (4-31) |
| `ATRIUM_SESSION_TTL_HOURS` | `720` | Session lifetime |
| `ATRIUM_COOKIE_SECURE` | `false` | Set `Secure` on the session cookie (enable behind HTTPS) |
| `ATRIUM_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `ATRIUM_PLUGINS_DIR` | `plugins` | Directory scanned for WebAssembly plugins (reload from admin UI/API or restart) |
| `ATRIUM_PLUGIN_DATA_DIR` | `plugin-data` | Per-plugin persistent storage directory (`/data` in WASM) |
| `ATRIUM_PLUGIN_TIMEOUT_MS` | `3000` | Timeout per plugin invocation |
| `ATRIUM_PLUGIN_TRUSTED_KEYS` | — | Comma-separated `key_id=base64` Ed25519 public keys for signed bundles |
| `ATRIUM_PLUGIN_SIGNATURE_POLICY` | `optional` | `optional` loads unsigned plugins; `require` rejects them |
| `ATRIUM_FILES_DIR` | `data/files` | Local storage directory for uploaded image resources |
| `ATRIUM_FILES_DRIVER` | `local` | `local` or `s3` |
| `ATRIUM_S3_BUCKET` | — | S3 bucket (required for `s3`) |
| `ATRIUM_S3_REGION` | `us-east-1` | S3 region |
| `ATRIUM_S3_ENDPOINT` | — | Custom S3-compatible endpoint (MinIO, R2, etc.) |
| `ATRIUM_S3_PREFIX` | `atrium` | Object key prefix |
| `ATRIUM_S3_ACCESS_KEY_ID` | — | Static access key (optional, default AWS credential chain) |
| `ATRIUM_S3_SECRET_ACCESS_KEY` | — | Static secret key |
| `ATRIUM_S3_PATH_STYLE` | `false` | Use path-style bucket URLs (often needed for MinIO) |
| `ATRIUM_IMAGE_MAX_DIMENSION` | `1600` | Max width/height of the resized main image |
| `ATRIUM_IMAGE_THUMBNAIL_DIMENSION` | `320` | Max width/height of thumbnails |
| `ATRIUM_SMTP_HOST` | — | SMTP host; when empty emails are logged by the log mailer |
| `ATRIUM_SMTP_PORT` | `587` | SMTP port |
| `ATRIUM_SMTP_USERNAME` | — | SMTP username (optional) |
| `ATRIUM_SMTP_PASSWORD` | — | SMTP password (optional) |
| `ATRIUM_SMTP_FROM` | `no-reply@localhost` | Sender address |
| `ATRIUM_PUBLIC_URL` | `http://localhost:8080` | Public base URL used in email links and OIDC redirects |
| `ATRIUM_AUTH_RATE_LIMIT_PER_MINUTE` | `60` | Per-IP limit on auth mutations (`0` disables limiting) |
| `ATRIUM_TRUST_PROXY` | `false` | Use the first `X-Forwarded-For` address for rate limiting (enable only behind a trusted proxy) |
| `ATRIUM_OIDC_ISSUER` | — | OIDC issuer URL; enables SSO login when set |
| `ATRIUM_OIDC_CLIENT_ID` | — | OIDC client ID (required with issuer) |
| `ATRIUM_OIDC_CLIENT_SECRET` | — | OIDC client secret (optional for public clients) |
| `ATRIUM_OIDC_REDIRECT_URL` | `$PUBLIC_URL/api/v1/auth/oidc/callback` | OIDC redirect URI registered with the provider |
| `ATRIUM_OIDC_LABEL` | `SSO` | Label of the SSO button on the sign-in page |
| `ATRIUM_BACKUP_DIR` | `backups` | Directory for automatic backups (empty disables auto backups) |
| `ATRIUM_BACKUP_INTERVAL_HOURS` | `24` | Interval between automatic backups |
| `ATRIUM_BACKUP_RETENTION` | `7` | Number of automatic backups kept in `ATRIUM_BACKUP_DIR` |
| `ATRIUM_JOBS_POLL_SECONDS` | `60` | Background job poll interval (`0` disables the worker) |
| `ATRIUM_SCIM_TOKEN` | — | Bearer token enabling SCIM 2.0 provisioning endpoints (empty disables) |
| `ATRIUM_SAML_IDP_METADATA` | — | SAML IdP metadata URL or file path (enables SAML SSO) |
| `ATRIUM_SAML_SP_KEY_FILE` | — | SAML SP private key PEM file (optional; ephemeral key when empty) |
| `ATRIUM_SAML_SP_CERT_FILE` | — | SAML SP certificate PEM file (optional; ephemeral cert when empty) |
| `ATRIUM_SAML_LABEL` | `SAML` | Label of the SAML button on the sign-in page |

### Single sign-on (OIDC and SAML)

Set `ATRIUM_OIDC_ISSUER`, `ATRIUM_OIDC_CLIENT_ID`, `ATRIUM_OIDC_CLIENT_SECRET`
and, if needed, `ATRIUM_OIDC_REDIRECT_URL`. Atrium discovers the provider
configuration, redirects users to the authorization endpoint with state and
nonce protection, verifies the ID token, and links or provisions a local
account by verified email.

SAML 2.0 SP-initiated SSO is enabled by setting `ATRIUM_SAML_IDP_METADATA`
(IdP metadata URL or file path); optionally configure stable SP credentials
with `ATRIUM_SAML_SP_KEY_FILE` and `ATRIUM_SAML_SP_CERT_FILE`. The SP metadata
is served at `/api/v1/auth/saml/metadata`, with ACS at
`/api/v1/auth/saml/acs`, and assertions provision/link accounts by NameID and
email attributes. Without static SP files an ephemeral self-signed key pair is
generated at startup (metadata changes across restarts).

Without configuration the sign-in page only shows local and invite flows.
Users can enable TOTP two-factor authentication from **My account**
(`/account`).

Commands:

```text
atrium [serve] --addr :8080     start the server (applies migrations automatically)
atrium migrate                  apply migrations and exit
atrium create-admin [flags]     create or promote an organization owner
atrium plugins list             list discovered WebAssembly plugins
atrium plugins keygen -key-id ID -output FILE
                                generate an Ed25519 plugin signing key
atrium plugins sign -dir DIR -key FILE
                                write plugin.sig for a plugin directory
atrium backup create [-output FILE]
atrium backup inspect FILE
atrium backup restore FILE
atrium jobs run-due             run due background jobs once
atrium jobs list                list schedules and recent job runs
atrium version                  print the version, commit and build date
```

### Backup, restore and jobs

Backups are zip archives (`.atrium-backup`) containing a manifest with SHA-256
checksums, a logical dump of all database tables and the stored image and
submission files. Owners can download a backup from the administration page
(`GET /api/v1/admin/backup`) or from the CLI:

```bash
./bin/atrium backup create -output atrium-backup.atrium-backup
./bin/atrium backup inspect atrium-backup.atrium-backup
# stop the server before restoring
./bin/atrium backup restore atrium-backup.atrium-backup
```

`backup restore` validates the archive and schema compatibility, writes an
automatic pre-restore backup next to the archive, then replaces the database
rows and restores the stored files in a single database transaction. Archives
from a different schema version are rejected; migrate/upgrade to the matching
Atrium version first.

A persistent job runner is started with the server. Default scheduled jobs
clean expired sessions/reset tokens/MFA challenges hourly, expired invitations
daily, job history monthly (90-day retention), send hour-bounded due-date
reminders hourly, process due webhook deliveries every minute and create
automatic backups in `ATRIUM_BACKUP_DIR` every 24 hours. One-shot jobs can be enqueued with retry
backoff (1, 2, 4… minutes, max 3 attempts), panics are trapped, interrupted
jobs are recovered after restart and executions are recorded in `job_runs`.
Use `atrium jobs list` or the administration page to inspect schedules/runs,
and `atrium jobs run-due` to process due jobs manually.

The SQLite database lives in the configured `ATRIUM_DB_DSN` file; use the
backup commands rather than copying only the database file because uploads
live in the file store (`ATRIUM_FILES_DIR` or S3). Put a reverse proxy (Caddy,
Traefik, nginx) in front for TLS and set `ATRIUM_COOKIE_SECURE=true`.

## Mobile PWA

Atrium ships a web app manifest (`/manifest.webmanifest`), 192/512px and
maskable PNG icons, theme colors and a service worker (`/sw.js`) registered
in production builds. Browsers that support installation show an **Install
app** button in the top bar; on iOS use **Share → Add to Home Screen**.
Standalone windows respect safe-area insets, the top bar becomes a compact
two-row layout with horizontally scrollable navigation and a mobile search
link, and touch targets are enlarged on small screens.

The service worker caches only the public app shell and static files:
navigation requests are network-first with a cached `/` fallback, `/assets/*`
and `/icons/*` are cache-first, and `/manifest.webmanifest` is network-first.
Authenticated API traffic (`/api/*`), `/healthz` and `/scim/*` is never
cached, and no offline data or mutation queue is provided. An offline banner
is shown when the browser loses connectivity. `sw.js` is served with
`Cache-Control: no-cache` and `Service-Worker-Allowed: /`, while hashed
assets and icons use long-lived caching; bump `CACHE_NAME` in `sw.js` when
changing precache behavior.

## Plugins (WebAssembly)

Drop a plugin directory into `ATRIUM_PLUGINS_DIR` (default `plugins/`) and
restart Atrium, or click **Reload plugins** in the admin page
(`POST /api/v1/admin/plugins/reload`, owner only). Each plugin is a directory
with a `plugin.json` manifest and a WASI WebAssembly binary:

```text
plugins/
  my-plugin/
    plugin.json
    plugin.wasm
```

The manifest declares the plugin id, version, host API version, capabilities
(`events`, `storage`, `http`), subscribed events, HTTP-invocable actions, a
read-only `config` map, optional editable `settings` (`string`, `secret`,
`boolean`, `number` or `select`, with label, description, default, required
flag, options and max length) and, for the `http` capability, a required
`http_allowlist` of exact hostnames or `*.example.com` wildcard subdomains.
Plugins run in a wazero sandbox: no raw network access, no filesystem except
their own `plugin-data/<id>` directory mounted as `/data` when `storage` is
granted, a 64 MiB memory limit, a per-call timeout, bounded input/output and
serialized per-plugin execution. Event plugins receive domain events such as
`course.created`, `course.deleted` and `user.registered`. Authenticated users
can invoke actions through:

```text
GET|POST /api/v1/plugins/{id}/actions/{action}
GET      /api/v1/plugins
```

Owners manage settings and reload plugins through:

```text
GET      /api/v1/admin/plugins/{id}/settings
PUT      /api/v1/admin/plugins/{id}/settings
POST     /api/v1/admin/plugins/reload
```

Settings are stored in `plugin_settings` and merged over manifest defaults into
the `config` object passed to actions and events. Secret values are never
returned by the API (only `secrets_set` flags) and are excluded from audit
metadata. Settings can be edited per plugin in the admin page. Invalid plugins
are reported in `atrium plugins list` and `/api/v1/plugins` with status
`invalid` and do not prevent the server from starting. Reload rescans the
directory, compiles new plugins, unloads removed ones and preserves stored
settings.

### Signed plugin bundles

A plugin directory can be signed with an Ed25519 key. `plugin.sig` contains a
versioned JSON manifest with `key_id`, the base64 signature and SHA-256
digests of every regular file in the directory except `plugin.sig` itself
(including nested assets). Extra, missing or modified files invalidate the
signature. Generate a key pair and sign a bundle from the CLI:

```bash
./bin/atrium plugins keygen -key-id release-2026 -output release-key.json
export ATRIUM_PLUGIN_TRUSTED_KEYS='release-2026=<base64 public key printed by keygen>'
export ATRIUM_PLUGIN_SIGNATURE_POLICY=require
./bin/atrium plugins sign -dir plugins/my-plugin -key release-key.json
```

Private key files are written with mode `0600` and are never overwritten.
Signed plugins are verified at startup and on reload: `verified` bundles load
when their `key_id` is trusted, while unknown keys, malformed signatures,
modified files or a missing `plugin.sig` under `require` policy are reported
as `invalid` plugins with a signature error and do not execute. Without
trusted keys, unsigned plugins remain loadable under the default `optional`
policy; a bundle carrying a signature still requires its key to be trusted.
The plugin listing includes a `signature` object (`verified`, `unsigned` or
`invalid` plus `key_id`), shown in the admin page. Signing proves integrity
and key possession but there is no certificate chain, expiry, revocation list
or online key rotation yet; rotate by adding a new key to
`ATRIUM_PLUGIN_TRUSTED_KEYS`, re-signing and removing the old key.

### Out-of-process (HTTP) plugins

Plugins can run outside the Go process as an HTTP sidecar instead of a WASM
module. Set `"runtime": "http"` and an `endpoint` URL (no `entrypoint`) in
`plugin.json`; an optional `auth_token_env` names an environment variable
whose value is sent as `Authorization: Bearer ...`:

```json
{
  "id": "remote-tips",
  "name": "Remote Tips",
  "version": "0.1.0",
  "api_version": 1,
  "runtime": "http",
  "endpoint": "http://127.0.0.1:18099/invoke",
  "auth_token_env": "REMOTE_TIPS_TOKEN",
  "capabilities": ["events", "widgets"],
  "events": ["course.created"],
  "actions": [{"name": "ping"}],
  "widgets": [{"id": "remote-summary", "slot": "dashboard", "action": "ping"}]
}
```

Atrium POSTs the same JSON invocation payload used for WASM stdin
(`kind`, `plugin`, `action`/`event`, request/user/config or event payload)
to `endpoint` with `Content-Type: application/json`, `Accept:
application/json`, `X-Atrium-Plugin: <id>` and `User-Agent:
Atrium-Plugin/1.0`. A 2xx JSON response is treated as the plugin output
(validated for actions/widgets, ignored for events); non-2xx responses and
transport failures become plugin errors. Redirects are not followed, proxies
are disabled, redirect/error bodies are truncated for diagnostics, and
output is limited to 1 MiB with the normal per-plugin timeout. Settings,
signed bundles, reload, event subscriptions and UI widgets work the same way
as for WASM plugins. A missing `auth_token_env` value marks the plugin
invalid at load/reload time.

The host does not spawn, supervise or health-check the sidecar and does not
sandbox its network or filesystem. `storage` and `http` capabilities are
rejected for the HTTP runtime. Start the example sidecar with:

```bash
cp -r examples/plugins/remote-tips plugins/
go run ./examples/plugins/remote-tips-server
curl -s -b cookies.txt http://localhost:8080/api/v1/plugins/remote-tips/actions/ping
```

### UI widgets

A plugin can declare a `widgets` capability plus up to 20 declarative widgets
placed in the `dashboard`, `course` or owner-only `admin` host slot. Each widget names a declared
plugin action returning a strict JSON document (`kind: "atrium.widget"`,
`version: 1`, optional `title`, 1–50 elements):

```json
{
  "kind": "atrium.widget",
  "version": 1,
  "title": "Study summary",
  "elements": [
    {"type": "text", "text": "Short focused sessions help retention."},
    {"type": "stat", "label": "Recommended session", "value": "25 min"},
    {"type": "list", "items": ["Recall key ideas", "Explain aloud"]},
    {"type": "link", "label": "Back to courses", "href": "/"}
  ]
}
```

Supported elements are `heading`, `text`, `badge` (tones `neutral`, `success`,
`warning`, `error`), `stat`, `list`, `link` (site-relative path or http(s) URL)
and `divider`. The host validates all output and renders it with React
components; plugins never inject HTML or JavaScript. Widget actions receive the
authenticated user, locale, `slot`, `widget_id`, and for course widgets the
`course_id` and `course_title` query values after the host checks course
access. The SPA loads widgets through:

```text
GET /api/v1/widgets/dashboard
GET /api/v1/courses/{courseId}/widgets
GET /api/v1/widgets/admin      (organization owner only)
```

Widgets are invoked on each page load (no server-side widget cache). Invalid
or failing widget actions are logged and skipped without affecting other
widgets or the page. See the `widget-demo` example.

Plugins with the `http` capability import the host module
`atrium.http_request(req_ptr, req_len, resp_ptr, resp_cap) -> i32` (WASM
linear-memory pointers). The host parses a JSON request (`method`, `url`,
optional `headers` map and `body`), checks the hostname against
`http_allowlist`, resolves it and rejects loopback, private, link-local,
multicast, CGNAT, documentation and reserved addresses before dialing the
validated IP. Redirects are not followed, proxies are disabled, requests time
out with the plugin call timeout, request bodies are capped at 64 KiB and
response bodies at 256 KiB (JSON response payload up to 1 MiB). The host
returns JSON `{"status":200,"headers":{...},"body":"..."}` or a negative error
code (`-1` arguments, `-2` invalid request, `-3` denied, `-4` upstream error,
`-5` too large). Four examples are provided in
[`examples/plugins/`](examples/plugins/README.md): `study-tips` (action +
setting), `course-journal` (events + storage), `http-client` (allowlisted
outbound HTTP) and `widget-demo` (dashboard and course UI widgets). They are
shipped unsigned so the optional policy works out of the box; sign them before
enabling `require`. The invocation contract is documented
in [`examples/plugins/README.md`](examples/plugins/README.md) and the design
rationale in [`docs/adr/0004-wasm-plugins.md`](docs/adr/0004-wasm-plugins.md).

## Image resources

Course managers can upload image resources with
`POST /api/v1/courses/{courseId}/resources/image` (multipart `section_id`,
`title`, `file`, PNG/JPEG/GIF/WebP up to 5 MiB). At upload time Atrium:

- validates and decodes the image;
- stores the original under a UUID key;
- generates a **resized** main variant bounded by
  `ATRIUM_IMAGE_MAX_DIMENSION` (default 1600px) when the image is larger;
- generates a **thumbnail** bounded by `ATRIUM_IMAGE_THUMBNAIL_DIMENSION`
  (default 320px) when the image is larger.

Derived variants are encoded as JPEG for JPEG sources and PNG otherwise (GIF
and WebP originals are preserved; derived variants are static). Images are
served through
`GET /api/v1/courses/{courseId}/resources/{resourceId}/image?size=original|large|thumb`
(default `large`, falling back to the original when no variant exists). The
course UI displays thumbnails linked to the original image.

Storage is local by default (`ATRIUM_FILES_DIR`). For S3 or S3-compatible
storage:

```bash
# Set endpoint for MinIO/R2 (optional)
export ATRIUM_FILES_DRIVER=s3
export ATRIUM_S3_BUCKET=my-bucket
export ATRIUM_S3_REGION=eu-west-3
export ATRIUM_S3_ENDPOINT=https://s3.example.com
export ATRIUM_S3_ACCESS_KEY_ID=...
export ATRIUM_S3_SECRET_ACCESS_KEY=...
export ATRIUM_S3_PATH_STYLE=true
./bin/atrium serve
```

## Architecture

Atrium is a **modular monolith**:

```text
cmd/atrium            CLI entry point and process wiring
internal/app          composition root, migrations, HTTP middleware
internal/platform     shared infrastructure and contracts (no feature logic)
  audit               Recorder interface
  auth                request principal context
  authz               roles and capability matrix
  config              environment configuration
  courseaccess        cross-module course authorization contract
  database            connection, migrations, dialect helpers
  directory           cross-module user lookup contract
  filestore           local filesystem and S3-compatible object storage
  httpapi             JSON helpers, errors, middleware
  idgen               UUIDs and random tokens
  mailer              SMTP and log mailers for transactional emails
  module              module manifest registry
  plugin              sandboxed WebAssembly plugin runtime (wazero)
  testutil            test helpers
internal/modules
  identity            users, sessions, password authentication
  orgs                organizations and memberships
  courses             courses, sections, enrolments, resources
  announcements       course announcements
  assignments         assignments, submissions, file attachments and grading
  gradebook           course gradebook from assignments, quizzes and manual items
  groups              organization cohorts and course groups
  forums              course discussion forums, threads and replies
  calendar            course events and assignment/quiz deadlines
  reports             course reports and CSV exports
  files               general course file uploads and downloads
  scorm               SCORM package import, multi-SCO navigation, runtime CMI and tracking
  lti                 LTI 1.3 tool registrations and launches
  notifications       in-app notifications, email preferences and reminders
  completion          course completion criteria and student progress
  scim                SCIM 2.0 user and group provisioning
  webhooks            signed domain-event webhooks and delivery log
  jobs                persistent background jobs and schedules
  backup              owner backup download endpoint
  quizzes             question banks, QCM, attempts and auto-grading
  audit               audit event storage and read API
  plugins             plugin listing, actions, settings and reload endpoints
  search              cross-module content search aggregation
examples/plugins      example WASM plugins (source + built plugin.wasm)
web                   React + TypeScript SPA (embedded via go:embed)
api/openapi.yaml      REST contract
docs/adr              architecture decision records
```

Rules enforced by `internal/app/architecture_test.go`:

- a feature module never imports another feature module; cross-module reads go
  through consumer-defined interfaces wired in `internal/app`;
- platform packages never import feature modules or the app;
- feature modules never import the app or CLI.

See [`docs/MODULES.md`](docs/MODULES.md) for the module contract and how to add
a module or extension point.

## Testing and guardrails

The project treats tests as the contract that makes AI-assisted changes safe.
Local `make check` runs Go formatting/vet/lint, race tests and frontend checks;
GitHub Actions CI additionally covers PostgreSQL, release scripts, macOS tray
builds and PR metadata checks. The combined checks include:

- Go formatting check, `go vet`, and `golangci-lint`;
- Go unit and integration tests with the race detector (`go test -race ./...`);
- PR title/template validation through `.github/workflows/pr-checks.yml`,
  `.github/scripts/check_pr.py` and `CONTRIBUTING.md`;
- HTTP end-to-end tests against a real SQLite database and full middleware;
- the same module and HTTP suites against PostgreSQL 17 when
  `ATRIUM_TEST_POSTGRES_DSN` is set (each test uses an isolated schema);
- authorization matrix tests for every service action;
- migration tests, including rollback of failed migrations;
- architecture import-boundary tests;
- plugin runtime tests: manifest validation, sandbox timeout recovery,
  example plugin actions, event dispatch and per-plugin storage persistence;
- desktop tray environment, URL/opener and server lifecycle tests;
- release metadata and packaging tests (including nFPM template builds and
  macOS app bundle assembly); the release workflow validates metadata, packages
  archives, packages and container images and publishes on version tags (see
  [`docs/RELEASING.md`](docs/RELEASING.md));
- translation key and placeholder parity tests between `en.json` and `fr.json`;
- frontend linting, formatting and import order with Biome, strict TypeScript
  checks (`noUncheckedIndexedAccess`, `noImplicitReturns`, etc.) and production
  build.

CI is split into focused quality jobs: `go-quality` (`gofmt`, `go mod tidy`
check, `go vet`, `golangci-lint` with complexity, gosec, context and nil
checks), `go-tests` (race tests with coverage artifact), `postgres-tests`
(race suite against PostgreSQL 17 with isolated schemas), `ts-quality` (Biome
check, TypeScript checks, build), `build-and-smoke` (single binary serving
SPA, API and example plugins), `security` (`govulncheck`, `npm audit`),
`workflow-scripts` (release metadata and packaging tests), `macos-tray`
(macOS tray cgo build and tests) and `PR checks` (title format and PR template
sections). See
[`CONTRIBUTING.md`](CONTRIBUTING.md) for the PR and CodeRabbit workflow and
[`docs/RELEASING.md`](docs/RELEASING.md) for the tagged release process.

Each module has a definition of done: migrations, service authorization and
validation tests, HTTP contract tests, translations for user-facing strings,
and an audit event for state-changing actions. Tests only reduce regression
risk; they do not replace code review for security and business logic.

CodeRabbit is configured in `.coderabbit.yaml` for pull requests targeting
`dev` (incremental English reviews, path filters and project path
instructions). Use feature branches and pull requests for changes to `dev`.

## Known limitations (v0.1)

- Single organization per instance (`org_default`); the schema already carries
  `org_id` for future multi-organization support.
- No email verification yet; sessions live in the
  database and expire after 30 days by default. TOTP MFA and OIDC SSO are
  supported; SAML, SCIM and per-account recovery codes are not implemented yet.
  Transactional emails (password reset, invitations) use SMTP when configured,
  otherwise they are logged to stderr for local development. Invitations are
  managed by owners from the admin page.
- PostgreSQL support is covered by the same migrations, services and HTTP
  suite in CI against PostgreSQL 17; connection pooling is configurable via
  `ATRIUM_DB_*` environment variables. Backups are portable across SQLite and
  PostgreSQL hosts using the same driver, but restoring a dump into a
  different database driver is rejected; PostgreSQL advisory locking is not
  used for multi-instance migrations.
- Validation messages returned in `error.fields` are English; the UI translates
  stable error codes, and field-level localization will come with the i18n
  server catalogs.
- Background jobs cover cleanup, job-history pruning, due-date reminders and
  automatic backups. Notifications are stored per user and delivered by email
  when enabled; push notifications, digest scheduling preferences and
  per-course muting are not implemented yet. Restore is
  CLI-only (no online restore endpoint) and plugin data directories are not
  included in backups. Audit writes are best-effort; plugin event dispatch is
  synchronous and failures are logged without failing the user request.
- WASM plugins have no raw socket access and no database access. Out-of-process
  HTTP plugins run outside Atrium's sandbox, are not spawned or supervised by
  the host, and have no health checks, retries, mTLS, streaming or capability
  mapping for storage/outbound HTTP; their endpoint is trusted administrator
  configuration and bearer tokens are read from the environment at load/reload.
  Plugin UI widgets are declarative server-rendered documents limited to the
  `dashboard` and `course` slots (no custom client JavaScript/CSS, interactive
  forms, admin slot or server-side caching yet). Signed bundles verify Ed25519 signatures against static
  `ATRIUM_PLUGIN_TRUSTED_KEYS` entries and cover files with SHA-256, without
  certificates, expiry/revocation lists or automatic key rotation. Opt-in
  outbound HTTP is restricted
  to manifest `http_allowlist` hosts and public IP addresses, does not follow
  redirects, disables proxies and does not provide a cookie jar; WebSockets,
  streaming bodies and DNS-over-HTTPS hosts still follow the same public-IP
  checks. Plugin settings are instance-wide (not per organization) and apply
  to actions and events. The admin page can reload plugins and edit settings;
  no plugin action invocation UI is provided.
- Any authenticated user can list plugins and invoke declared actions; finer
  per-plugin permissions are not implemented yet.
- The PWA provides installability, responsive navigation and a cached app
  shell only; it does not cache API data, queue offline mutations, deliver
  Web Push notifications (notifications remain in-app and email) or run a
  background sync worker. Service worker updates activate on the next page
  load without an in-app update prompt.
- Search uses portable case-insensitive substring matching (`LOWER(...) LIKE`)
  across titles, summaries/descriptions and a few text fields, with simple
  exact/prefix/contains ranking, a 2–100 character query range and a maximum
  of 50 results. It respects course access and group restrictions but does
  not search inside uploaded file contents, provide stemming/full-text
  indexing, typo tolerance, category filters or plugin-provided results yet.
- Webhook subscriptions are organization-wide, target http(s) URLs, sign
  payloads with `X-Atrium-Signature: sha256=...`, retry up to 5 attempts with
  backoff and keep a delivery log; per-webhook filtering beyond event patterns
  and secret rotation UI are not implemented yet.
- SCIM 2.0 provisioning supports `/scim/v2/Users` and `/scim/v2/Groups`
  (basic `eq` filters, pagination, PATCH/PUT/DELETE; DELETE deactivates/revokes
  sessions; groups map to organization cohorts). ServiceProviderConfig, bulk,
  /Me and full SCIM filter grammar are not implemented yet.
- SAML 2.0 supports SP-initiated SSO with IdP metadata loaded at startup
  (URL or file), static or ephemeral SP keys, and links accounts by NameID/email
  attributes. IdP-initiated SSO, single logout, metadata auto-refresh and
  encrypted assertions beyond library defaults are not covered by tests yet.
- Course completion criteria cover all assignments submitted, all quizzes
  passed and a minimum grade percentage; manual overrides, per-resource
  completion and completion certificates are not implemented yet. Group
  restrictions currently cover assignments, quizzes and forums (not course
  files/resources), and completion progress counts all course activities.
- General course files accept common documents, images, archives and
  audio/video up to 25 MiB, up to 200 files per course; they are served as
  authenticated attachments and included in instance backups.
- Quizzes support multiple-choice (with optional partial credit) and
  short-answer questions, pass scores, review modes and one image attachment
  per question (PNG/JPEG/GIF/WebP up to 5 MiB). Question editing in the UI is
  limited to create/delete while PUT update exists in API; timed attempts and
  multiple/general file attachments per question are not implemented yet.
- SCORM support covers package import, multi-SCO table-of-contents
  navigation (nested items, item selection via `?item=`) and a SCORM
  1.2/2004 `API`/`API_1484_11` bridge persisting per-item status, score,
  lesson location, suspend data, session time and bounded CMI key/value data
  (max 200 keys, 64 KiB per value, 128 KiB total) with resume on relaunch and
  simple package roll-up. It does not implement full IMS Simple Sequencing
  rules (prerequisites, objectives, rollup rules), `adl.nav.request`
  sequencing controls, accumulated total time or complete RTE data models.
  LTI 1.3 supports resource-link launches signed by the platform JWKS, Deep
  Linking content selection (`ltiResourceLink` items), NRPS context
  memberships and AGS assignment line items/score passback for assignments
  via OAuth2 client-assertion tokens (tool JWKS URL required). Dynamic
  registration, quiz/gradebook AGS line items and AGS result containers are
  not implemented yet.
- Image resources support PNG, JPEG, GIF and WebP up to 5 MiB, stored locally
  or in S3-compatible storage. Derived variants are JPEG or PNG only; there is
  no CDN/public signed URL mode, crop/format conversion API or animated
  thumbnail support yet.
- Markdown is rendered client-side with `react-markdown` and GFM support; raw
  HTML is not enabled. Other text fields (quiz questions, submissions, feedback)
  remain plain text, and there is no WYSIWYG editor or server-side Markdown
  rendering for emails/exports yet.
- Assignment file submissions accept common document/image/archive extensions
  up to 10 MiB, with at most 5 files per submission; files are served as
  authenticated attachments and cleaned up with the assignment (or when its
  course is deleted). Gradebook totals use simple point sums by default or normalized weighted
  categories when categories are defined (weights total at most 100; unassigned
  items are excluded from the weighted percentage). Formulas and manual
  feedback editing UI are not implemented yet (feedback exists in the API and
  can be managed).

## Roadmap

Near term: additional widget slots or full-text search indexing.

Later: multi-tenant support, Web Push notifications and background sync.

## License

Atrium is licensed under the GNU Affero General Public License v3.0. See
[`LICENSE`](LICENSE).
