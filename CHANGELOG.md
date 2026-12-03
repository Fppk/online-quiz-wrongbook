# Changelog

All notable changes to this project are documented in this file.

## [v1.0.0] - 2026-12-03

### Added
- Project repository governance, MIT license, GitHub Actions CI, and SSOT system contract (`docs/CONTRACT.md`, `docs/SKILL_MCP_TUTOR.md`).
- Strictly 3NF SQLite schema (`db/schema.sql`) with 5 base tables, 2 views, 2 indexes, 2 symmetric triggers, dev seed (`db/seed_dev.sql`), and `dao.Store` / `SQLiteStore`.
- Strategy-pattern objective graders (`Grader`, `NormalizeAnswer`), salted SHA-256 auth service, non-blocking release cold-start admin creation, and transactional JSON batch import (`<= 500` questions).
- Go 1.22+ stdlib HTTP router with PRG (`303 See Other`), `PublicQuestionDTO` API masking, offline HTML5 SSR templates (`templates/*.html`), and JSON-RPC 2.0 MCP endpoint (`POST /mcp`).
- Comprehensive unit, DAO trigger/rollback, HTTP integration/security/concurrency tests, and performance benchmarks.
