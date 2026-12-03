# 在线公开题库与个人错题刷题系统

> 《软件工程》课程设计完整工程源码仓库（独立作者：杨怿骅，班级：软件 2404，学号：20240022172）。

## 1. 项目简介与技术栈

系统定位为面向高校计算机及软件工程等课程的**轻量级公域可访问自主刷题与个人错题闭环平台**：

- **后端**：Go 1.26（纯标准库 `net/http`、`database/sql`、`html/template`、`crypto/sha256`、`encoding/json`、`flag`，零第三方 Web/ORM/MCP 黑盒依赖）。
- **数据库**：单文件嵌入式 SQLite（唯一直接依赖 `modernc.org/sqlite v1.63.0`，零 CGO 跨平台编译），严格遵循 3NF，包含 5 张基础表、2 个视图、2 个性能索引与 2 个对称触发器。
- **前端**：服务端模板渲染（7 个原生 HTML5/CSS 模板，零 Node.js、零外部 CDN，断网机房可 100% 运行）+ PRG（`303 See Other`）防刷新重复提交。
- **开放 AI 接入**：标准 JSON-RPC 2.0 MCP 服务端（`POST /mcp`）+ 个人 SHA-256 Bearer 访问令牌鉴权，暴露 4 个最小权限受控工具（`list_subjects`、`get_user_wrong_questions`、`get_user_subject_stats`、`import_questions_draft` 强制 `ARCHIVED` 待人工审核）。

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

## 3. 目录结构与软件部件映射（C01～C12）

| 模块 | 物理路径 | 部件编号与职责 |
| --- | --- | --- |
| `M01` | `main.go` | `C01` CLI 解析（`-mode`/`-addr`/`-init-admin`/`-db`）、双模式初始化与服务启动 |
| `M02` | `internal/model/models.go` | `C02` 领域模型、`PublicQuestionDTO` 脱敏结构、枚举常量与视图 DTO |
| `M03` | `db/`、`internal/dao/` | `C03` 3NF DDL 与测试种子；`C04` `Store` 接口与哨兵错误；`C05` `SQLiteStore` |
| `M04` | `internal/service/` | `C06` `Grader` 策略与 `NormalizeAnswer`；`C07` 加盐哈希/会话/冷启动；`C08` 刷题与导题业务 |
| `M05` | `internal/handler/`、`internal/mcp/` | `C09` HTTP 路由/PRG/安全中间件；`C10` 纯 GET 视图组装；`C12` JSON-RPC 2.0 MCP 服务端 |
| `M06` | `templates/*.html` | `C11` 7 个零外部依赖服务端渲染 HTML5 模板 |

## 4. 质量门禁与常用命令

```bash
make check       # gofmt 校验 + go vet + go test -race -cover ./...
make bench       # 运行判分与事务性能基准测试
make build-all   # 编译 Linux 与 Windows (GOOS=windows GOARCH=amd64) 可执行文件
```
