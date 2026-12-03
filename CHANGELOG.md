# Changelog

All notable changes to this project are documented in this file.

## [v1.1.1] - 2026-12-03

### Changed
- Expanded `db/sample_questions.json` from 5 to 10 validated sample questions across 软件工程, 数据库系统, and 计算机网络 to align 1:1 with system test case `FT-10`.
- Added `TestSampleQuestionsJSONImport10` verifying full transactional 10-question batch import.

## [v1.1.0] - 2026-12-03

### Added
- **Engineering & UX Standards Baseline (`docs/ENGINEERING_STANDARDS.md`)**: Mapped Go Web, OWASP Secure Headers, RFC 9110 / RFC 9457 / RFC 8288, OpenAPI 3.1, MCP Streamable HTTP (2025-11-25), and WCAG 2.2 AA / WAI-ARIA APG / Nielsen's 10 Usability Heuristics to concrete implementations.
- **Single-Binary Embedded Assets (`assets.go`) & Production Lifecycle (`main.go`)**: Embedded `templates/*.html`, `static/*`, `db/schema.sql`, and `db/seed_dev.sql` via `embed.FS`; added `log/slog` structured logging, `signal.NotifyContext` graceful shutdown with `PRAGMA wal_checkpoint(TRUNCATE)`, hardened HTTP server timeouts, and background expired session cleanup (`SessionStore.StartCleanup`).
- **Security & Observability Middleware (`internal/handler/middleware.go`)**: Panic recovery, `X-Request-Id` context propagation, structured access logging, OWASP security headers (`nosniff`, `DENY`, `Referrer-Policy`, `Permissions-Policy`, strict zero-inline CSP, `Cache-Control: no-store` on private routes), and Go 1.25+ `http.NewCrossOriginProtection()` CSRF defense.
- **RFC 9457 Problem Details, Conditional Caching & OpenAPI 3.1 (`internal/handler/api.go`)**: Added `/healthz`, `/api/openapi.json`, `/api/v1/subjects`, `/api/v1/questions`, `/api/v1/questions/{id}`, plus strict query validation, strong `ETag` (`304 Not Modified`), `X-Total-Count`, and RFC 8288 `Link` pagination headers on `/api/questions`.
- **MCP Streamable HTTP Upgrade (`internal/mcp/mcp_server.go`)**: Added HTTP method (`405` + `Allow: POST`) and Content-Type guards, protocol version negotiation (`2025-11-25` / `2025-03-26` / `2024-11-05`) with `MCP-Protocol-Version` header, `ping`, `202 Accepted` for JSON-RPC notifications, `WWW-Authenticate` on `-32001`, tool `annotations`, `structuredContent`, and `subject_id`/`limit` filters on `get_user_wrong_questions`.
- **Interactive UI/UX & WCAG 2.2 Overhaul (`static/app.css`, `static/app.js`, `templates/*.html`)**: Rebuilt all views with zero-CDN CSS/JS (`?v=1.1.0`), skip link, single-row desktop nav with live wrong-book badge, one-time HttpOnly `quiz_flash` cookies (clean URLs), `<progress>` practice & mastery meters, interactive 答题卡 question grid, post-submit option highlighting, keyboard shortcuts (`A-D`/`1-4`/`Enter`/`←`/`→`), accessible `<dialog>` confirmations, 1-click copy headers, collapsible wrong-book recall `<details>`, 4-tab admin console with dynamic question-type adapter, and styled `error.html` (403/404/500).

## [v1.0.0] - 2026-12-03

### Added
- Project repository governance, MIT license, GitHub Actions CI, and SSOT system contract (`docs/CONTRACT.md`, `docs/SKILL_MCP_TUTOR.md`).
- Strictly 3NF SQLite schema (`db/schema.sql`) with 5 base tables, 2 views, 2 indexes, 2 symmetric triggers, dev seed (`db/seed_dev.sql`), and `dao.Store` / `SQLiteStore`.
- Strategy-pattern objective graders (`Grader`, `NormalizeAnswer`), salted SHA-256 auth service, non-blocking release cold-start admin creation, and transactional JSON batch import (`<= 500` questions).
- Go 1.22+ stdlib HTTP router with PRG (`303 See Other`), `PublicQuestionDTO` API masking, offline HTML5 SSR templates (`templates/*.html`), and JSON-RPC 2.0 MCP endpoint (`POST /mcp`).
- Comprehensive unit, DAO trigger/rollback, HTTP integration/security/concurrency tests, and performance benchmarks.
