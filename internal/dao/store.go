package dao

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"online-quiz-wrongbook/internal/model"

	// 引入纯 Go 实现的 SQLite 驱动，彻底免除 Linux/Windows 下的 CGO 与 C 编译器依赖。
	// 注意：modernc.org/sqlite 注册的 database/sql 驱动名称固定为 "sqlite"。
	_ "modernc.org/sqlite"
)

// ============================================================================
// M03（C04）：数据仓储抽象接口、哨兵错误映射与 SQLite 会话初始化
// 采用依赖倒置原则使业务服务层（M04）完全解耦底层嵌入式 SQLite 驱动细节。
// ============================================================================

// 仓储层领域哨兵错误，用于把底层数据库驱动错误统一转换为清晰的业务语义提示。
var (
	// ErrNotFound 表示按主键、用户名或令牌哈希检索的目标记录不存在。
	ErrNotFound = errors.New("目标记录不存在")
	// ErrDuplicateUsername 拦截 users.username 唯一约束冲突，供注册流程友好提示。
	ErrDuplicateUsername = errors.New("该用户名已被注册")
	// ErrDuplicateSubject 拦截 subjects.name 唯一约束冲突，供后台建科提示。
	ErrDuplicateSubject = errors.New("该科目名称已存在")
	// ErrQuestionArchived 在向非 PUBLISHED 题目写入新流水时返回，保护软下架边界。
	ErrQuestionArchived = errors.New("该题目已下架，暂不支持新提交作答")
)

// Store 定义全系统数据访问层契约（Repository Pattern）。
// 所有方法均需使用参数化 SQL 占位符（?），严禁字符串拼接查询条件。
type Store interface {
	// --- 用户认证与个人 MCP 访问令牌管理 ---

	// CountAdmins 返回库内已有管理员人数，供 release 模式无阻塞冷启动判定。
	CountAdmins() (int, error)
	// CreateUser 新增注册用户（role 限定 student/admin），用户名冲突时返回 ErrDuplicateUsername。
	CreateUser(username, passwordHash, role string) (int64, error)
	// GetUserByUsername 按用户名精确查找用户记录。
	GetUserByUsername(username string) (model.User, error)
	// GetUserByID 按用户主键查找用户记录。
	GetUserByID(id int64) (model.User, error)
	// UpdateUserAPITokenHash 更新用户个人 MCP Bearer 访问令牌的 SHA-256 哈希。
	UpdateUserAPITokenHash(userID int64, tokenHash string) error
	// GetUserByAPITokenHash 根据令牌 SHA-256 摘要反查令牌所有者，用于 MCP 身份鉴权。
	GetUserByAPITokenHash(tokenHash string) (model.User, error)

	// --- 科目与公域题库管理 ---

	// ListSubjects 列出全量科目并左连接统计各科目当前已上架（PUBLISHED）题量。
	ListSubjects() ([]model.Subject, error)
	// CreateSubject 新增科目分类，科目名冲突时返回 ErrDuplicateSubject。
	CreateSubject(name, description string) (int64, error)
	// ListPublishedQuestions 按可选科目与题型筛选公域已上架题目，固定按 id 升序输出。
	ListPublishedQuestions(subjectID int64, qType string) ([]model.Question, error)
	// ListAllQuestionsForAdmin 按科目筛选后台全量题目（包含 PUBLISHED 与 ARCHIVED）。
	ListAllQuestionsForAdmin(subjectID int64) ([]model.Question, error)
	// GetQuestionByID 按主键读取单题完整属性（含标准答案、解析与上架状态）。
	GetQuestionByID(id int64) (model.Question, error)
	// CreateQuestion 写入单道新题目，返回新生成的题目主键。
	CreateQuestion(q model.Question) (int64, error)
	// UpdateQuestionStatus 软更新题目状态为 PUBLISHED 或 ARCHIVED，绝不物理删题。
	UpdateQuestionStatus(id int64, status string) error
	// BatchImportQuestions 在单一显式事务内批量建科并插题，任一失败整批回滚。
	BatchImportQuestions(items []model.ImportQuestionItem, defaultStatus string) (int, error)

	// --- 作答流水、个人错题本与分科目统计查询 ---

	// InsertAnswerRecord 校验题目处于 PUBLISHED 后写入正式流水并激发错题对称触发器。
	InsertAnswerRecord(userID, questionID int64, userAnswer string, isCorrect bool) (int64, error)
	// GetAnswerRecordByID 强制校验 user_id 归属后返回指定流水记录，防止横向越权查看。
	GetAnswerRecordByID(userID, recordID int64) (model.AnswerRecord, error)
	// ListUserWrongQuestions 查询 v_user_wrong_questions 视图返回本人 ACTIVE 错题列表。
	ListUserWrongQuestions(userID int64) ([]model.WrongQuestionItem, error)
	// MarkWrongQuestionMastered 将本人错题本中的指定 ACTIVE 错题手动标记为 MASTERED。
	MarkWrongQuestionMastered(userID, questionID int64) error
	// ListUserSubjectStats 查询 v_subject_stats 视图统计本人各科目刷题数与正确率。
	ListUserSubjectStats(userID int64) ([]model.SubjectStat, error)
}

// OpenAndInit 打开 SQLite 数据库文件（或 :memory:）并从磁盘路径执行建表 DDL 初始化。
// 初始化步骤严格包含：单连接约束、显式开启外键、WAL 模式以及执行 schema.sql。
func OpenAndInit(dbPath, schemaPath string) (*sql.DB, error) {
	schemaBytes, err := os.ReadFile(schemaPath)
	if err != nil {
		return nil, fmt.Errorf("读取 SQL 文件 %s 失败: %w", schemaPath, err)
	}
	return OpenAndInitSQL(dbPath, string(schemaBytes))
}

// OpenAndInitSQL 打开 SQLite 数据库文件（或 :memory:）并直接执行传入的建表 DDL 字符串。
// 供 embed.FS 内嵌资源启动与跨目录单文件运行使用。
func OpenAndInitSQL(dbPath, schemaSQL string) (*sql.DB, error) {
	if dbPath != ":memory:" {
		// 使用 filepath.Dir 确保跨平台目录路径兼容性（兼容 Linux '/' 与 Windows '\'）。
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("创建数据库目录失败: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 数据库失败: %w", err)
	}

	// 将最大打开连接数限制为 1：
	// 1. 避免本地磁盘文件在高并发下发生多连接写入锁冲突（database is locked）；
	// 2. 保证使用 ":memory:" 运行单元测试时全部查询落在同一内存实例内。
	db.SetMaxOpenConns(1)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接 SQLite 数据库失败: %w", err)
	}

	// SQLite 默认关闭外键检查，必须在建连后立刻显式开启以保证参照完整性。
	if _, err := db.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("开启外键约束失败: %w", err)
	}

	// 磁盘持久化库开启预写日志（WAL）与 5 秒忙碌等待阈值提升并发读性能。
	if dbPath != ":memory:" {
		_, _ = db.Exec("PRAGMA journal_mode = WAL;")
		_, _ = db.Exec("PRAGMA busy_timeout = 5000;")
	}

	if err := ExecSQLString(db, schemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// ExecSQLFile 读取指定路径的 SQL 脚本文件并在当前库连接上一次性执行。
func ExecSQLFile(db *sql.DB, sqlPath string) error {
	content, err := os.ReadFile(sqlPath)
	if err != nil {
		return fmt.Errorf("读取 SQL 文件 %s 失败: %w", sqlPath, err)
	}
	if err := ExecSQLString(db, string(content)); err != nil {
		return fmt.Errorf("执行 SQL 脚本 %s 失败: %w", sqlPath, err)
	}
	return nil
}

// ExecSQLString 在当前数据库连接上直接执行 SQL 文本（支持内嵌 DDL/种子脚本）。
func ExecSQLString(db *sql.DB, sqlText string) error {
	if _, err := db.Exec(sqlText); err != nil {
		return fmt.Errorf("执行 SQL 语句失败: %w", err)
	}
	return nil
}
