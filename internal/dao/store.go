package dao

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"online-quiz-wrongbook/internal/model"

	// 注册纯 Go 实现的零 CGO SQLite 驱动，保障 Linux/Windows 跨平台直接编译。
	_ "modernc.org/sqlite"
)

// 仓储层领域哨兵错误定义，屏蔽底层驱动特有错误字符串。
var (
	ErrNotFound          = errors.New("目标记录不存在")
	ErrDuplicateUsername = errors.New("该用户名已被注册")
	ErrDuplicateSubject  = errors.New("该科目名称已存在")
	ErrQuestionArchived  = errors.New("该题目已下架，暂不支持新提交作答")
)

// Store 定义数据访问层抽象接口（Repository Pattern）。
// 业务层与外部服务均通过该接口操作持久化数据，与底层 SQLite 实现完全解耦。
type Store interface {
	// 用户认证与个人 MCP 访问令牌管理
	CountAdmins() (int, error)
	CreateUser(username, passwordHash, role string) (int64, error)
	GetUserByUsername(username string) (model.User, error)
	GetUserByID(id int64) (model.User, error)
	UpdateUserAPITokenHash(userID int64, tokenHash string) error
	GetUserByAPITokenHash(tokenHash string) (model.User, error)

	// 科目与公域题库管理
	ListSubjects() ([]model.Subject, error)
	CreateSubject(name, description string) (int64, error)
	ListPublishedQuestions(subjectID int64, qType string) ([]model.Question, error)
	ListAllQuestionsForAdmin(subjectID int64) ([]model.Question, error)
	GetQuestionByID(id int64) (model.Question, error)
	CreateQuestion(q model.Question) (int64, error)
	UpdateQuestionStatus(id int64, status string) error
	BatchImportQuestions(items []model.ImportQuestionItem, defaultStatus string) (int, error)

	// 作答流水、个人错题本与分科目统计查询（均带 user_id 归属约束）
	InsertAnswerRecord(userID, questionID int64, userAnswer string, isCorrect bool) (int64, error)
	GetAnswerRecordByID(userID, recordID int64) (model.AnswerRecord, error)
	ListUserWrongQuestions(userID int64) ([]model.WrongQuestionItem, error)
	MarkWrongQuestionMastered(userID, questionID int64) error
	ListUserSubjectStats(userID int64) ([]model.SubjectStat, error)
}

// OpenAndInit 打开 SQLite 数据库并执行建表 DDL 脚本初始化。
// 若 dbPath 不为 ":memory:"，将自动创建父目录并开启 WAL 与忙碌超时。
func OpenAndInit(dbPath, schemaPath string) (*sql.DB, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("创建数据库目录失败: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 数据库失败: %w", err)
	}

	// 单连接写约束：避免本地文件多连接锁竞争，同时确保 ":memory:" 单测共享同一实例。
	db.SetMaxOpenConns(1)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接 SQLite 数据库失败: %w", err)
	}

	// 显式开启外键完整性校验（SQLite 默认关闭）。
	if _, err := db.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("开启外键约束失败: %w", err)
	}

	// 文件库启用 WAL 与忙碌超时提升并发读写稳定性。
	if dbPath != ":memory:" {
		_, _ = db.Exec("PRAGMA journal_mode = WAL;")
		_, _ = db.Exec("PRAGMA busy_timeout = 5000;")
	}

	if err := ExecSQLFile(db, schemaPath); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// ExecSQLFile 读取并执行指定路径的 SQL 脚本文件。
func ExecSQLFile(db *sql.DB, sqlPath string) error {
	content, err := os.ReadFile(sqlPath)
	if err != nil {
		return fmt.Errorf("读取 SQL 文件 %s 失败: %w", sqlPath, err)
	}
	if _, err := db.Exec(string(content)); err != nil {
		return fmt.Errorf("执行 SQL 脚本 %s 失败: %w", sqlPath, err)
	}
	return nil
}
