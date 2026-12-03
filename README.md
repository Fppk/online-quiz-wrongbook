# 在线公开题库与个人错题刷题系统

> 《软件工程》课程设计完整工程源码仓库（独立作者：杨怿骅，班级：软件 2404，学号：20240022172）。

## 1. 项目简介与技术栈

系统定位为面向高校计算机及软件工程等课程的**轻量级公域可访问自主刷题与个人错题闭环平台**，严格对齐 [系统契约总表](docs/CONTRACT.md) 与 [工程与体验规范基线](docs/ENGINEERING_STANDARDS.md)：

- **后端工程化（Go 1.26 纯标准库）**：基于 `net/http`（Go 1.25+ `CrossOriginProtection` 防 CSRF）、`log/slog`（dev 文本 / release JSON 结构化日志）、`signal.NotifyContext` 优雅停机与 WAL 落盘、`embed.FS` 单文件资产内嵌（[assets.go](assets.go)）、OWASP Secure Headers 与严格零内联 CSP。
- **REST & 运维接口**：兼容保留 `GET /api/questions` 脱敏数组，同时提供标准化 `GET /api/v1/subjects`、`GET /api/v1/questions`、`GET /api/v1/questions/{id}`、RFC 9457 `application/problem+json` 错误规范、强 `ETag`（`304` 条件缓存）、`Link` 分页头、`GET /api/openapi.json`（OpenAPI 3.1.0）及 `GET /healthz` 探活。
- **数据库（SQLite 3NF）**：单文件嵌入式 SQLite（唯一直接依赖 `modernc.org/sqlite v1.63.0`，零 CGO 跨平台编译），包含 5 张基础表、2 个视图、2 个性能索引与 2 个对称触发器。
- **交互前端（WCAG 2.2 AA / WAI-ARIA APG）**：外置零 CDN 资产（`static/app.css`、`static/app.js` + 8 个 HTML5 服务端模板），无内联 `<script>`/`style=`，支持一次性 HttpOnly Flash Cookie（URL 保持干净）、答题卡直跳、`<kbd>` 键盘快捷键（`A-D`/`1-4`/`Enter`/`←`/`→`）、做完即时绿/红/漏选视觉高亮、主动回忆折叠解析、`<dialog>` 危操二次确认及后台题型自适应表单。
- **开放 AI 接入（MCP Streamable HTTP）**：纯标准库 JSON-RPC 2.0 服务端（`POST /mcp`），支持 `2025-11-25` 版本协商、`ping`、`202 Accepted` 通知、工具 `annotations` 与 `structuredContent`，通过个人 SHA-256 Bearer 令牌隔离暴露 4 个受控工具。

## 2. 快速运行

### 开发演示模式（每次启动重建 `data/dev.db` 并灌入测试种子数据）
```bash
go run . -mode=dev -addr=:8080
```
- 预置管理员：`admin` / `Admin123!`
- 预置学习者：`student1` / `Student123!`

### 发布持久化模式（默认保留 `data/release.db` 数据与无阻塞首次冷启动）
```bash
go run . -mode=release -addr=:8080 -init-admin=admin:Admin123!
```
> 编译产物已通过 `embed.FS` 内嵌前端模板、静态资源与 SQL 脚本，支持跨目录直接启动单文件。

## 3. 目录结构与规范映射

| 模块 | 物理路径 | 职责与规范覆盖 |
| --- | --- | --- |
| `M01` | `main.go`、`assets.go` | CLI 解析、`embed.FS` 内嵌、`slog` 初始化与信号优雅停机 |
| `M02` | `internal/model/models.go` | 领域模型、`PublicQuestionDTO` 脱敏结构与枚举常量 |
| `M03` | `db/`、`internal/dao/` | 3NF DDL 与测试种子；`Store` 接口；参数化 SQL 与显式事务 |
| `M04` | `internal/service/` | 策略判分、`NormalizeAnswer`、加盐认证、后台会话清理与题型校验 |
| `M05` | `internal/handler/`、`internal/mcp/` | 安全中间件链、RFC 9457 REST/OpenAPI API、Flash PRG 与 MCP 2025 服务端 |
| `M06` | `static/`、`templates/*.html` | 严格 CSP 无外部 CDN CSS/JS 及 8 个无障碍 SSR 模板 |
| 规范 | `docs/` | `CONTRACT.md`、`SKILL_MCP_TUTOR.md`、`ENGINEERING_STANDARDS.md` |

## 4. 质量门禁与常用命令

```bash
make check       # gofmt 校验 + go vet + go test -race -cover ./...
make bench       # 运行判分与事务性能基准测试
make build-all   # 编译 Linux 与 Windows (GOOS=windows GOARCH=amd64) 可执行文件
```
