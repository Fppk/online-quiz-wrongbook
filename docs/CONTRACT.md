# 《在线公开题库与个人错题刷题系统》系统契约总表（唯一事实源 SSOT）

> **用途**：本文件是设计文档与工程编码的**唯一事实源（Single Source of Truth）**。  
> **维护人**：杨怿骅（`20240022172`，软件 2404）。

---

## 1. 核心枚举与业务规则契约

| 概念 | 允许取值（数据库与代码完全一致） | 中文含义 | 业务约束说明 |
| --- | --- | --- | --- |
| 用户角色 (`users.role`) | `student` / `admin` | 注册学习者 / 系统管理员 | 页面公开注册固定为 `student`；仅 `admin` 可管理科目、录入/上下架/批量导入题目 |
| 题型 (`questions.q_type`) | `SINGLE` / `MULTI` / `JUDGE` | 单选题 / 多选题 / 判断题 | 判断题固定 `option_a="正确"`、`option_b="错误"`、`option_c=""`、`option_d=""` |
| 题目状态 (`questions.status`) | `PUBLISHED` / `ARCHIVED` | 已上架 / 已下架 | **禁止物理删除或修改已发布题目答案**；改题须“下架旧题 + 发布新题”；下架后禁止新提交作答，完整保留历史流水与错题 |
| 错题状态 (`wrong_book.status`) | `ACTIVE` / `MASTERED` | 待巩固 / 已掌握 | 答错自动置 `ACTIVE` 且 `wrong_count+1`；重刷答对自动置 `MASTERED` |
| 答案格式规范 | 单选 `"A"`～`"D"`；多选 `"AB"`～`"ABCD"`；判断 `"A"` 或 `"B"` | 标准化答案串 | 存库与判分前均须经 `NormalizeAnswer()` 去空格、转大写、仅保留 `A-D` 并去重升序排列 |

### 1.1 安全参数、输入边界与错误映射契约
1. **账号与密码校验**：
   - 用户名正则：`^[a-zA-Z0-9_]{3,32}$`（不合法提示“用户名须为 3～32 位字母、数字或下划线”）；
   - 密码长度：`6～64` 字符（禁止纯空白）；
   - 密码哈希公式：`salt + "$" + hex(sha256(salt + ":" + password))`（注册使用 `crypto/rand` 生成 16 字节随机十六进制盐；开发种子使用固定盐 `devsalt`）。
2. **会话（Session）与 Cookie**：
   - Cookie 名固定 `quiz_session`，`HttpOnly: true`、`SameSite: http.SameSiteLaxMode`、`Path: "/"`、有效期 24 小时；
   - Session 存储于服务端内存（`sync.RWMutex` + `map[string]SessionInfo`）。
3. **请求体积与批量上限**：
   - 普通表单 POST 请求 `http.MaxBytesReader` 限流 **64 KB**（`64 << 10`）；
   - 管理员 JSON 批量导题限流 **2 MB**（`2 << 20`），单次数量上限 **500 题**；
   - 导入前业务层逐题校验：`SINGLE` 答案须为 1 位 `A-D`、`MULTI` 答案须为 >= 2 位 `A-D` 且对应选项列非空、`JUDGE` 答案须为 `A` 或 `B`；任意一题失败返回 `"第 N 题校验失败：<具体原因>"`，整批拒绝入库。
4. **仓储层哨兵错误（`internal/dao/store.go`）**：
   - `ErrNotFound`、`ErrDuplicateUsername`、`ErrDuplicateSubject`。

---

## 2. 数据库物理契约（3NF）

> 运行约定：打开 SQLite 连接后必须执行 `PRAGMA foreign_keys = ON;`；约束 `db.SetMaxOpenConns(1)`；文件库开启 `WAL` 与 `busy_timeout=5000`。

- **5 张基表**：`users`、`subjects`、`questions`、`answer_records`、`wrong_book`
- **2 个视图**：`v_user_wrong_questions`（含 `WHERE wb.status = 'ACTIVE'`）、`v_subject_stats`
- **2 个索引**：`idx_questions_subject_type`、`idx_records_user_time`
- **2 个对称触发器**：`trg_auto_wrong_book`、`trg_auto_master_wrong`

---

## 3. 软件部件与架构编号总表

| 模块编号 | 目录 / 包名 | 中文名称 | 部件编号与物理文件 |
| --- | --- | --- | --- |
| `M01` | `main` | 入口与运行模式管理模块 | `C01` `main.go` |
| `M02` | `internal/model` | 领域模型与 DTO 模块 | `C02` `models.go` |
| `M03` | `db` + `internal/dao` | 数据库与仓储访问模块 | `C03` `schema.sql`/`seed_dev.sql`、`C04` `store.go`、`C05` `quiz_dao.go` |
| `M04` | `internal/service` | 核心业务与判分策略模块 | `C06` `grader.go`、`C07` `auth_service.go`、`C08` `quiz_service.go` |
| `M05` | `internal/handler` + `internal/mcp` | Web 路由与 MCP 接入模块 | `C09` `handler.go`、`C10` `pages.go`、`C12` `mcp_server.go` |
| `M06` | `templates` | 原生 HTML 表现层模块 | `C11` `layout.html`、`index.html`、`practice.html`、`wrong_book.html`、`stats.html`、`auth.html`、`admin.html` |

---

## 4. HTTP 路由、MCP 与运行参数

- **HTTP 路由（18 条）**：`GET /{$}`、`GET /practice`、`POST /practice/submit`、`GET /login`、`POST /login`、`POST /register`、`POST /logout`、`GET /wrong-book`、`POST /wrong-book/{qid}/master`、`GET /stats`、`POST /stats/token`、`POST /mcp`、`GET /admin`、`POST /admin/subjects`、`POST /admin/questions`、`POST /admin/questions/{id}/status`、`POST /admin/questions/import`、`GET /api/questions`。
- **MCP 工具（4 个）**：`list_subjects`、`get_user_wrong_questions`、`get_user_subject_stats`、`import_questions_draft`（仅限 `admin` 令牌且强制以 `ARCHIVED` 入库）。
- **CLI 参数**：`-mode=dev|release`、`-addr=:8080`、`-init-admin=admin:密码`、`-db=""`（可覆盖默认库路径）。
