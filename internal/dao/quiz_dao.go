package dao

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"online-quiz-wrongbook/internal/model"
)

// SQLiteStore 基于标准库 database/sql 与 SQLite 实现 Store 仓储接口。
type SQLiteStore struct {
	db *sql.DB
}

// NewSQLiteStore 创建关联已初始化数据库连接的数据仓储实例。
func NewSQLiteStore(db *sql.DB) *SQLiteStore {
	return &SQLiteStore{db: db}
}

// CountAdmins 查询当前系统中已存在的管理员数量，用于无阻塞冷启动判断。
func (s *SQLiteStore) CountAdmins() (int, error) {
	var cnt int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM users WHERE role = ?`, model.RoleAdmin).Scan(&cnt)
	return cnt, err
}

// CreateUser 写入新用户并返回自增主键，拦截唯一索引冲突映射为 ErrDuplicateUsername。
func (s *SQLiteStore) CreateUser(username, passwordHash, role string) (int64, error) {
	res, err := s.db.Exec(
		`INSERT INTO users (username, password_hash, role) VALUES (?, ?, ?)`,
		username, passwordHash, role,
	)
	if err != nil {
		if isUniqueConstraintErr(err, "username") {
			return 0, ErrDuplicateUsername
		}
		return 0, err
	}
	return res.LastInsertId()
}

// GetUserByUsername 按用户名检索完整用户信息。
func (s *SQLiteStore) GetUserByUsername(username string) (model.User, error) {
	return s.scanUser(`SELECT id, username, password_hash, role, api_token_hash, created_at FROM users WHERE username = ?`, username)
}

// GetUserByID 按用户主键检索用户信息。
func (s *SQLiteStore) GetUserByID(id int64) (model.User, error) {
	return s.scanUser(`SELECT id, username, password_hash, role, api_token_hash, created_at FROM users WHERE id = ?`, id)
}

// UpdateUserAPITokenHash 更新指定用户的 MCP Bearer 令牌 SHA-256 摘要。
func (s *SQLiteStore) UpdateUserAPITokenHash(userID int64, tokenHash string) error {
	res, err := s.db.Exec(`UPDATE users SET api_token_hash = ? WHERE id = ?`, tokenHash, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetUserByAPITokenHash 根据令牌 SHA-256 摘要定位令牌所属用户，供 MCP 服务端鉴权调用。
func (s *SQLiteStore) GetUserByAPITokenHash(tokenHash string) (model.User, error) {
	if strings.TrimSpace(tokenHash) == "" {
		return model.User{}, ErrNotFound
	}
	return s.scanUser(
		`SELECT id, username, password_hash, role, api_token_hash, created_at FROM users WHERE api_token_hash = ?`,
		tokenHash,
	)
}

func (s *SQLiteStore) scanUser(query string, arg any) (model.User, error) {
	var u model.User
	err := s.db.QueryRow(query, arg).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.APITokenHash, &u.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.User{}, ErrNotFound
	}
	return u, err
}

// ListSubjects 查询全量科目列表，并左连接统计各科目当前已上架（PUBLISHED）题量。
func (s *SQLiteStore) ListSubjects() ([]model.Subject, error) {
	const q = `
SELECT s.id, s.name, s.description,
       COUNT(CASE WHEN q.status = 'PUBLISHED' THEN 1 END) AS published_count,
       s.created_at
FROM subjects s
LEFT JOIN questions q ON q.subject_id = s.id
GROUP BY s.id, s.name, s.description, s.created_at
ORDER BY s.id ASC`

	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var subjects []model.Subject
	for rows.Next() {
		var sub model.Subject
		if err := rows.Scan(&sub.ID, &sub.Name, &sub.Description, &sub.PublishedCount, &sub.CreatedAt); err != nil {
			return nil, err
		}
		subjects = append(subjects, sub)
	}
	return subjects, rows.Err()
}

// CreateSubject 新增科目分类，重名时映射返回 ErrDuplicateSubject。
func (s *SQLiteStore) CreateSubject(name, description string) (int64, error) {
	res, err := s.db.Exec(
		`INSERT INTO subjects (name, description) VALUES (?, ?)`,
		name, description,
	)
	if err != nil {
		if isUniqueConstraintErr(err, "name") {
			return 0, ErrDuplicateSubject
		}
		return 0, err
	}
	return res.LastInsertId()
}

// ListPublishedQuestions 按可选科目与题型条件查询已上架公开题目（固定按 id 升序）。
func (s *SQLiteStore) ListPublishedQuestions(subjectID int64, qType string) ([]model.Question, error) {
	query := `
SELECT q.id, q.subject_id, s.name, q.q_type, q.stem,
       q.option_a, q.option_b, q.option_c, q.option_d,
       q.correct_answer, q.explanation, q.status, q.created_at
FROM questions q
JOIN subjects s ON q.subject_id = s.id
WHERE q.status = 'PUBLISHED'`

	var args []any
	if subjectID > 0 {
		query += ` AND q.subject_id = ?`
		args = append(args, subjectID)
	}
	if qType != "" {
		query += ` AND q.q_type = ?`
		args = append(args, qType)
	}
	query += ` ORDER BY q.id ASC`

	return s.queryQuestions(query, args...)
}

// ListAllQuestionsForAdmin 查询后台全部题目（含 PUBLISHED 与 ARCHIVED 状态）。
func (s *SQLiteStore) ListAllQuestionsForAdmin(subjectID int64) ([]model.Question, error) {
	query := `
SELECT q.id, q.subject_id, s.name, q.q_type, q.stem,
       q.option_a, q.option_b, q.option_c, q.option_d,
       q.correct_answer, q.explanation, q.status, q.created_at
FROM questions q
JOIN subjects s ON q.subject_id = s.id`

	var args []any
	if subjectID > 0 {
		query += ` WHERE q.subject_id = ?`
		args = append(args, subjectID)
	}
	query += ` ORDER BY q.id DESC`

	return s.queryQuestions(query, args...)
}

func (s *SQLiteStore) queryQuestions(query string, args ...any) ([]model.Question, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Question
	for rows.Next() {
		var item model.Question
		if err := rows.Scan(
			&item.ID, &item.SubjectID, &item.SubjectName, &item.QType, &item.Stem,
			&item.OptionA, &item.OptionB, &item.OptionC, &item.OptionD,
			&item.CorrectAnswer, &item.Explanation, &item.Status, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

// GetQuestionByID 按主键查询单题完整信息（含科目名与上架状态）。
func (s *SQLiteStore) GetQuestionByID(id int64) (model.Question, error) {
	const query = `
SELECT q.id, q.subject_id, s.name, q.q_type, q.stem,
       q.option_a, q.option_b, q.option_c, q.option_d,
       q.correct_answer, q.explanation, q.status, q.created_at
FROM questions q
JOIN subjects s ON q.subject_id = s.id
WHERE q.id = ?`

	var item model.Question
	err := s.db.QueryRow(query, id).Scan(
		&item.ID, &item.SubjectID, &item.SubjectName, &item.QType, &item.Stem,
		&item.OptionA, &item.OptionB, &item.OptionC, &item.OptionD,
		&item.CorrectAnswer, &item.Explanation, &item.Status, &item.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Question{}, ErrNotFound
	}
	return item, err
}

// CreateQuestion 写入单道新题目，默认若未指定状态则设置为 PUBLISHED。
func (s *SQLiteStore) CreateQuestion(q model.Question) (int64, error) {
	status := q.Status
	if status == "" {
		status = model.QuestionStatusPublished
	}
	res, err := s.db.Exec(
		`INSERT INTO questions
         (subject_id, q_type, stem, option_a, option_b, option_c, option_d, correct_answer, explanation, status)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		q.SubjectID, q.QType, q.Stem, q.OptionA, q.OptionB, q.OptionC, q.OptionD, q.CorrectAnswer, q.Explanation, status,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateQuestionStatus 软更新题目状态为 PUBLISHED 或 ARCHIVED，严禁物理删除。
func (s *SQLiteStore) UpdateQuestionStatus(id int64, status string) error {
	if status != model.QuestionStatusPublished && status != model.QuestionStatusArchived {
		return fmt.Errorf("非法的题目状态: %s", status)
	}
	res, err := s.db.Exec(`UPDATE questions SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// BatchImportQuestions 在单个显式事务中批量建科并导入全部题目。
// 若任意题目插入违反约束则立即回滚整批，防止产生半成品脏数据。
func (s *SQLiteStore) BatchImportQuestions(items []model.ImportQuestionItem, defaultStatus string) (int, error) {
	if defaultStatus != model.QuestionStatusPublished && defaultStatus != model.QuestionStatusArchived {
		return 0, fmt.Errorf("非法的批量导入目标状态: %s", defaultStatus)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	subjectIDs := make(map[string]int64)
	imported := 0

	for _, it := range items {
		subName := strings.TrimSpace(it.Subject)
		subID, ok := subjectIDs[subName]
		if !ok {
			subID, err = getOrCreateSubjectTx(tx, subName)
			if err != nil {
				return 0, err
			}
			subjectIDs[subName] = subID
		}

		if _, err := tx.Exec(
			`INSERT INTO questions
             (subject_id, q_type, stem, option_a, option_b, option_c, option_d, correct_answer, explanation, status)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			subID, it.QType, it.Stem, it.OptionA, it.OptionB, it.OptionC, it.OptionD,
			it.CorrectAnswer, it.Explanation, defaultStatus,
		); err != nil {
			return 0, err
		}
		imported++
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return imported, nil
}

func getOrCreateSubjectTx(tx *sql.Tx, name string) (int64, error) {
	var id int64
	err := tx.QueryRow(`SELECT id FROM subjects WHERE name = ?`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := tx.Exec(`INSERT INTO subjects (name, description) VALUES (?, '')`, name)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// InsertAnswerRecord 在事务中校验题目仍处于 PUBLISHED 状态后写入个人作答流水。
// 写入同时将由 SQLite 对称触发器原子驱动 wrong_book 状态流转。
func (s *SQLiteStore) InsertAnswerRecord(userID, questionID int64, userAnswer string, isCorrect bool) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var status string
	err = tx.QueryRow(`SELECT status FROM questions WHERE id = ?`, questionID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if status != model.QuestionStatusPublished {
		return 0, ErrQuestionArchived
	}

	correctInt := 0
	if isCorrect {
		correctInt = 1
	}

	res, err := tx.Exec(
		`INSERT INTO answer_records (user_id, question_id, user_answer, is_correct) VALUES (?, ?, ?, ?)`,
		userID, questionID, userAnswer, correctInt,
	)
	if err != nil {
		return 0, err
	}
	recordID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return recordID, nil
}

// GetAnswerRecordByID 强制校验归属关系后返回指定作答流水。
func (s *SQLiteStore) GetAnswerRecordByID(userID, recordID int64) (model.AnswerRecord, error) {
	var rec model.AnswerRecord
	var isCorr int
	err := s.db.QueryRow(
		`SELECT id, user_id, question_id, user_answer, is_correct, answered_at
         FROM answer_records
         WHERE id = ? AND user_id = ?`,
		recordID, userID,
	).Scan(&rec.ID, &rec.UserID, &rec.QuestionID, &rec.UserAnswer, &isCorr, &rec.AnsweredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.AnswerRecord{}, ErrNotFound
	}
	if err != nil {
		return model.AnswerRecord{}, err
	}
	rec.IsCorrect = isCorr == 1
	return rec, nil
}

// ListUserWrongQuestions 通过视图 v_user_wrong_questions 按 user_id 隔离查询当前待巩固错题。
func (s *SQLiteStore) ListUserWrongQuestions(userID int64) ([]model.WrongQuestionItem, error) {
	const q = `
SELECT wrong_id, user_id, wrong_count, wrong_status, updated_at,
       question_id, subject_name, q_type, stem,
       option_a, option_b, option_c, option_d,
       correct_answer, explanation, question_status
FROM v_user_wrong_questions
WHERE user_id = ?
ORDER BY updated_at DESC, question_id ASC`

	rows, err := s.db.Query(q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []model.WrongQuestionItem
	for rows.Next() {
		var it model.WrongQuestionItem
		if err := rows.Scan(
			&it.WrongID, &it.UserID, &it.WrongCount, &it.WrongStatus, &it.UpdatedAt,
			&it.QuestionID, &it.SubjectName, &it.QType, &it.Stem,
			&it.OptionA, &it.OptionB, &it.OptionC, &it.OptionD,
			&it.CorrectAnswer, &it.Explanation, &it.QuestionStatus,
		); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// MarkWrongQuestionMastered 将本人错题本中指定的 ACTIVE 错题手动标记为已掌握（MASTERED）。
func (s *SQLiteStore) MarkWrongQuestionMastered(userID, questionID int64) error {
	res, err := s.db.Exec(
		`UPDATE wrong_book
         SET status = 'MASTERED', updated_at = datetime('now', 'localtime')
         WHERE user_id = ? AND question_id = ? AND status = 'ACTIVE'`,
		userID, questionID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListUserSubjectStats 通过视图 v_subject_stats 查询本人分科目作答次数与正确率。
func (s *SQLiteStore) ListUserSubjectStats(userID int64) ([]model.SubjectStat, error) {
	const q = `
SELECT user_id, subject_id, subject_name, total_attempts, correct_count, accuracy_pct
FROM v_subject_stats
WHERE user_id = ?
ORDER BY subject_id ASC`

	rows, err := s.db.Query(q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var stats []model.SubjectStat
	for rows.Next() {
		var st model.SubjectStat
		if err := rows.Scan(
			&st.UserID, &st.SubjectID, &st.SubjectName,
			&st.TotalAttempts, &st.CorrectCount, &st.AccuracyPct,
		); err != nil {
			return nil, err
		}
		stats = append(stats, st)
	}
	return stats, rows.Err()
}

func isUniqueConstraintErr(err error, col string) bool {
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") && strings.Contains(msg, col)
}
