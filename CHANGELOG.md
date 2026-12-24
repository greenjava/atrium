# Changelog

All notable changes to Atrium are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.0] - 2026-12-24

### Added

- GNU Affero General Public License v3.0 (`LICENSE`), included in release
  archives.
- Linux `.deb` and `.rpm` packages with a systemd unit and default
  `/etc/atrium/atrium.env` configuration, per-user Windows `.msi` installers
  and a multi-architecture container image for releases, alongside the simple
  binary archives.
- A universal `atrium-tray` desktop application for Linux, macOS and Windows
  with a tray menu to open Atrium, open the data folder or log file and quit,
  packaged with Linux desktop entries, Windows MSI shortcuts and a macOS
  `Atrium.app` bundle.

## [0.1.0] - 2026-12-24

### Added

- A single-binary, modular LMS with an embedded React + TypeScript SPA, mobile
  PWA app shell and English/French interface.
- Accounts, cookie sessions with CSRF protection, password reset, invitations,
  TOTP two-factor authentication, OIDC and SAML single sign-on, SCIM 2.0
  provisioning and per-IP authentication rate limiting.
- Organization roles and capabilities, courses, sections, enrolment, resources,
  uploaded images, announcements, assignments, submissions, grades, weighted
  gradebooks, reports with CSV export and cross-module content search.
- Quizzes with multiple-choice and short-answer questions, auto-grading,
  partial credit and review modes; forums, calendar events, cohorts, course
  groups, group restrictions, notifications, due-date reminders and course
  completion tracking.
- SCORM multi-SCO runtime with CMI persistence, LTI 1.3 launches, Deep Linking,
  NRPS membership sync and AGS score passback.
- Signed outbound webhooks, persistent background jobs, versioned backup and
  restore, an owner audit trail and an administration page.
- SQLite by default with PostgreSQL support, S3-compatible file storage and
  SMTP email delivery.
- Sandboxed WebAssembly and out-of-process HTTP plugins with actions, events,
  declarative widgets, administrator settings, live reload, signed bundles and
  an allowlisted outbound HTTP bridge.
- Release automation producing Linux, macOS and Windows archives with SHA-256
  checksums and GitHub releases from version tags.

[Unreleased]: https://github.com/greenjava/atrium/compare/v0.2.0...dev
[0.2.0]: https://github.com/greenjava/atrium/releases/tag/v0.2.0
[0.1.0]: https://github.com/greenjava/atrium/releases/tag/v0.1.0
