# 工程规范与标准合规基线（Engineering & UX Standards Baseline）

> 本文档整理并映射本项目全面对齐的 Go Web 工程规范、HTTP / REST API 规范、MCP 协议规范以及 Web 交互式界面与无障碍标准（同时严格兼容 `docs/CONTRACT.md` 唯一事实源契约）。

---

## 1. Go Web 与生产级服务端工程规范

依据 **Effective Go**、**Google Go Style Guide**、**Go Modules Layout（`go.dev/doc/modules/layout`）** 及 **Go 1.25+ 标准库安全实践**：

| 规范条目 | 标准来源 | 本项目落盘实现 |
| --- | --- | --- |
| 模块分层与可见性 | `go.dev/doc/modules/layout` | 根目录保持简洁入口（`main.go`、`assets.go`），内部包置于 `internal/{model,dao,service,handler,mcp}`，依赖方向严格单向：`handler/mcp -> service -> dao -> model` |
| 静态资源内嵌 | Go 1.16+ `embed.FS` | `assets.go` 通过 `//go:embed templates/*.html static/* db/schema.sql db/seed_dev.sql` 将模板、样式脚本与 SQL 脚本打入单文件可执行程序，任意工作目录均可启动 |
| 结构化可观测日志 | Go 1.21+ `log/slog` | `main.go` 在 `-mode=dev` 下输出可读文本日志，在 `-mode=release` 下输出标准 JSON 结构化日志；访问日志携带 `request_id`、`method`、`path`、`status`、`bytes`、`duration_ms` |
| 优雅停机与资源回收 | Go `os/signal` + `http.Server.Shutdown` | `main.go` 监听 `SIGINT`/`SIGTERM` 触发 10s 超时上下文优雅关停连接池，退出前执行 `PRAGMA wal_checkpoint(TRUNCATE)` 并安全关闭 SQLite 连接；`SessionStore.StartCleanup` 定期清理过期会话 |
| HTTP Server 超时加固 | Go `net/http` 安全实践 | 显式设置 `ReadHeaderTimeout: 5s`、`ReadTimeout: 15s`、`WriteTimeout: 30s`、`IdleTimeout: 60s`、`MaxHeaderBytes: 1MB`，防御 Slowloris 慢连接耗尽攻击 |
| 原生 CSRF 防护 | Go 1.25+ `http.NewCrossOriginProtection()` | 利用 Fetch Metadata（`Sec-Fetch-Site`）与 `Origin/Host` 校验阻断跨站伪造写请求；为 Bearer 鉴权的 `POST /mcp` 放行，拒绝对浏览器表单的跨站 POST（返回 `403`） |
| OWASP 安全响应头 | OWASP Secure Headers Project | 全站统一注入 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: strict-origin-when-cross-origin`、`Permissions-Policy: camera=(), microphone=(), geolocation=()` 及零内联严格 `Content-Security-Policy`（`default-src 'self'; script-src 'self'; style-src 'self'; form-action 'self'; frame-ancestors 'none'`）；登录态与后台页附加 `Cache-Control: no-store` |
| 缓冲模板渲染与 Panic 恢复 | Go `html/template` + Recover 中间件 | `renderPage` 先渲染至 `bytes.Buffer` 确认无误后再写入响应头，杜绝半截 HTML + HTTP 200；`recoverMiddleware` 统一捕获异常并按路径返回规范 JSON 或友好 500 页面 |
| 错误与上下文传播 | Google Go Style Guide | 使用 `fmt.Errorf("...: %w", err)` 保留错误链；`/healthz` 数据库探活显式透传 `r.Context()` |

---

## 2. HTTP / REST API 与 MCP 协议规范

依据 **RFC 9110（HTTP Semantics）**、**RFC 9457（Problem Details for HTTP APIs）**、**RFC 8288（Web Linking）**、**OpenAPI 3.1** 及 **Model Context Protocol（MCP）Streamable HTTP 规范（2025-03-26 / 2025-11-25）**：

| 规范条目 | 标准来源 | 本项目落盘实现 |
| --- | --- | --- |
| 机器可读错误响应 | **RFC 9457** `application/problem+json` | 所有 API 与 JSON 异常统一返回包含 `type`、`title`、`status`、`detail`、`instance`、`request_id` 及可选 `invalid_params` 的标准 Problem Details 载荷 |
| 语义化状态码与方法约束 | **RFC 9110** | 区分 `200 OK`、`303 See Other`（PRG）、`304 Not Modified`（ETag）、`400 Bad Request`、`403 Forbidden`、`404 Not Found`、`405 Method Not Allowed`（带 `Allow` 头）、`500`/`503` |
| 条件请求与缓存 | **RFC 9110** `ETag` / `If-None-Match` | `GET /api/questions`、`GET /api/v1/*` 依据响应载荷生成强 `ETag` 与 `Cache-Control: public, max-age=30`，命中 `If-None-Match` 返回 `304 Not Modified`；静态资源 `max-age=3600` |
| 分页与超媒体链接 | **RFC 8288** `Link` + Envelope | `GET /api/questions` 保留数组形态兼容契约并支持 `?limit=&offset=&q=` 及 `X-Total-Count`/`Link` 响应头；`GET /api/v1/questions` 提供标准 `{data, meta}` 分页信封 |
| 契约自描述与探活 | OpenAPI 3.1.0 + Healthcheck | `GET /api/openapi.json` 提供完整机器可读 OpenAPI 3.1 规范；`GET /healthz` 实测数据库连通性返回 `200`/`503` |
| MCP Streamable HTTP 协商 | MCP `2025-11-25` / `2025-03-26` / `2024-11-05` | `POST /mcp`（非 `POST` 返回 `405` + `Allow: POST`），支持 `initialize` 协议版本协商与 `MCP-Protocol-Version` 响应头、`ping` 心跳、通知消息返回 `202 Accepted` 空体、`-32001` 附带 `WWW-Authenticate: Bearer realm="mcp"`、工具定义含 `title`/`annotations` 与 `structuredContent` |

---

## 3. 交互式界面（UI/UX）与无障碍设计规范

依据 **W3C WCAG 2.2 AA 级**、**WAI-ARIA Authoring Practices Guide（APG）** 及 **Nielsen 十大可用性原则（10 Usability Heuristics）**：

| 规范条目 | 标准来源 | 本项目落盘实现 |
| --- | --- | --- |
| 系统状态可见性与即时反馈 | Nielsen #1 / WCAG 4.1.3 | 顶部固定导航高亮 `aria-current="page"` 与错题角标计数；刷题进度条（`role="progressbar"`）+ 答题卡实时编号；提交后选项卡片直接标注绿勾「你的选择 / 正确答案」与红叉「你的误选」；Flash 提示改用一次性 HttpOnly `quiz_flash` Cookie，URL 地址栏保持干净 |
| 无障碍结构与键盘操控 | WCAG 2.2 (2.4.1, 2.4.13, 2.5.8) / APG | 页面顶部提供「跳至主内容」链接，严格使用 `<header>`/`<nav>`/`<main>`/`<footer>`/`<fieldset>`/`<legend>`；`:focus-visible` 高对比度焦框；所有按钮与选项触控高度 `>= 44px`；支持 `A-D`/`1-4` 选答案、`Enter` 提交或下一题、`←`/`→` 切换题目 |
| 组织信息架构与渐进披露 | Nielsen #6 / #8 | 首页增加快捷入口与科目进度概览卡片；错题本页选项垂直清晰排版，答案解析采用 `<details>` 折叠实现“先回忆再对照”；后台管理采用 `role="tablist"` 4 标签页分组治理、批导、录题与建科 |
| 防止误操作与错误恢复 | Nielsen #5 / #9 | 删除/重置 MCP 令牌、下架已上架题目、手动标为已掌握均提供标准模态 `<dialog>` 二次确认；录题表单随题型（`SINGLE`/`MULTI`/`JUDGE`）动态适配选项输入与答案选择器，杜绝判断题默认值误导；表单提交前空选拦截并附带中文纠错提示 |
| 严格零 CDN 与零内联执行 | CSP Level 3 / 离线机房交付 | 样式（`/static/app.css`）与交互脚本（`/static/app.js`）完全独立外置并内嵌进二进制，模板零 `style=` 属性与零 `<script>` 内联块；在关闭 JS 的纯表单环境下仍 100% 可用（渐进增强） |
