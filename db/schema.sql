-- 在线公开题库与个人错题刷题系统数据库建表脚本（严格遵循 3NF）
PRAGMA foreign_keys = ON;

-- 1. 用户表：保存学习者与管理员账号、加盐口令摘要及个人 MCP 令牌哈希
CREATE TABLE IF NOT EXISTS users (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    username       TEXT NOT NULL UNIQUE CHECK (length(trim(username)) >= 3),
    password_hash  TEXT NOT NULL CHECK (length(trim(password_hash)) > 0), -- 格式：salt$sha256hex
    role           TEXT NOT NULL CHECK (role IN ('student', 'admin')),
    api_token_hash TEXT NOT NULL DEFAULT '', -- 个人 MCP 访问令牌的 SHA-256 哈希
    created_at     TEXT NOT NULL DEFAULT (datetime('now', 'localtime'))
);

-- 2. 科目表：存储课程科目分类信息
CREATE TABLE IF NOT EXISTS subjects (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
    description TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT (datetime('now', 'localtime'))
);

-- 3. 题目表：将选项拆分为 4 个原子列，满足第一范式 1NF 与第三范式 3NF
CREATE TABLE IF NOT EXISTS questions (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    subject_id     INTEGER NOT NULL,
    q_type         TEXT NOT NULL CHECK (q_type IN ('SINGLE', 'MULTI', 'JUDGE')),
    stem           TEXT NOT NULL CHECK (length(trim(stem)) > 0),
    option_a       TEXT NOT NULL CHECK (length(trim(option_a)) > 0),
    option_b       TEXT NOT NULL CHECK (length(trim(option_b)) > 0),
    option_c       TEXT NOT NULL DEFAULT '',
    option_d       TEXT NOT NULL DEFAULT '',
    correct_answer TEXT NOT NULL CHECK (length(trim(correct_answer)) > 0),
    explanation    TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'PUBLISHED' CHECK (status IN ('PUBLISHED', 'ARCHIVED')),
    created_at     TEXT NOT NULL DEFAULT (datetime('now', 'localtime')),
    FOREIGN KEY (subject_id) REFERENCES subjects(id)
);

-- 4. 个人作答流水表：仅记录已登录用户的正式作答记录，游客试做不写入
CREATE TABLE IF NOT EXISTS answer_records (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     INTEGER NOT NULL,
    question_id INTEGER NOT NULL,
    user_answer TEXT NOT NULL,
    is_correct  INTEGER NOT NULL CHECK (is_correct IN (0, 1)),
    answered_at TEXT NOT NULL DEFAULT (datetime('now', 'localtime')),
    FOREIGN KEY (user_id) REFERENCES users(id),
    FOREIGN KEY (question_id) REFERENCES questions(id)
);

-- 5. 个人错题本表：由下方对称触发器自动维护 ACTIVE/MASTERED 状态与错误次数
CREATE TABLE IF NOT EXISTS wrong_book (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id     INTEGER NOT NULL,
    question_id INTEGER NOT NULL,
    wrong_count INTEGER NOT NULL DEFAULT 1 CHECK (wrong_count >= 1),
    status      TEXT NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'MASTERED')),
    updated_at  TEXT NOT NULL DEFAULT (datetime('now', 'localtime')),
    UNIQUE (user_id, question_id),
    FOREIGN KEY (user_id) REFERENCES users(id),
    FOREIGN KEY (question_id) REFERENCES questions(id)
);

-- 视图 1：用户待巩固错题视图（仅暴露 status = 'ACTIVE' 的待巩固错题）
CREATE VIEW IF NOT EXISTS v_user_wrong_questions AS
SELECT
    wb.id AS wrong_id,
    wb.user_id,
    wb.wrong_count,
    wb.status AS wrong_status,
    wb.updated_at,
    q.id AS question_id,
    s.name AS subject_name,
    q.q_type,
    q.stem,
    q.option_a,
    q.option_b,
    q.option_c,
    q.option_d,
    q.correct_answer,
    q.explanation,
    q.status AS question_status
FROM wrong_book wb
JOIN questions q ON wb.question_id = q.id
JOIN subjects s ON q.subject_id = s.id
WHERE wb.status = 'ACTIVE';

-- 视图 2：用户各科目答题统计视图（个人统计页面直接查询）
CREATE VIEW IF NOT EXISTS v_subject_stats AS
SELECT
    ar.user_id,
    s.id AS subject_id,
    s.name AS subject_name,
    COUNT(ar.id) AS total_attempts,
    COALESCE(SUM(ar.is_correct), 0) AS correct_count,
    ROUND(100.0 * COALESCE(SUM(ar.is_correct), 0) / COUNT(ar.id), 1) AS accuracy_pct
FROM answer_records ar
JOIN questions q ON ar.question_id = q.id
JOIN subjects s ON q.subject_id = s.id
GROUP BY ar.user_id, s.id, s.name;

-- 索引 1：加速按科目、题型与发布状态筛选公开题目
CREATE INDEX IF NOT EXISTS idx_questions_subject_type
ON questions (subject_id, q_type, status);

-- 索引 2：加速按用户查询作答流水与分科目统计聚合
CREATE INDEX IF NOT EXISTS idx_records_user_time
ON answer_records (user_id, answered_at DESC);

-- 对称触发器 1：写入答错流水时自动新增或累加个人错题并置为 ACTIVE
CREATE TRIGGER IF NOT EXISTS trg_auto_wrong_book
AFTER INSERT ON answer_records
FOR EACH ROW
WHEN NEW.is_correct = 0
BEGIN
    INSERT INTO wrong_book (user_id, question_id, wrong_count, status, updated_at)
    VALUES (NEW.user_id, NEW.question_id, 1, 'ACTIVE', datetime('now', 'localtime'))
    ON CONFLICT(user_id, question_id) DO UPDATE SET
        wrong_count = wrong_book.wrong_count + 1,
        status      = 'ACTIVE',
        updated_at  = datetime('now', 'localtime');
END;

-- 对称触发器 2：写入答对流水时若本人错题本处于 ACTIVE，则自动标记为 MASTERED
CREATE TRIGGER IF NOT EXISTS trg_auto_master_wrong
AFTER INSERT ON answer_records
FOR EACH ROW
WHEN NEW.is_correct = 1
BEGIN
    UPDATE wrong_book
    SET status     = 'MASTERED',
        updated_at = datetime('now', 'localtime')
    WHERE user_id     = NEW.user_id
      AND question_id = NEW.question_id
      AND status      = 'ACTIVE';
END;
