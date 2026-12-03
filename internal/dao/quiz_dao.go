package dao

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"online-quiz-wrongbook/internal/model"
)

// ============================================================================
// M03（C05）：基于参数化 SQL 与显式事务的 SQLite 仓储实现
// 全部语句使用 ? 绑定参数防止 SQL 注入；多步骤写操作全部包裹在显式 Tx 中。
// ============================================================================

// SQLiteStore 实现 dao.Store 接口，封装针对 SQLite 的全部数据访问细节。
type SQLiteStore struct {
	db *sql.DB
}

// NewSQLiteStore 构造绑定给定 SQLite 数据库句柄的仓储对象。
func NewSQLiteStore(db *sql.DB) *SQLiteStore {
	return &SQLiteStore{db: db}
}

// CountAdmins 查询当前库内角色为 admin 的用户总数。
func (s *SQLiteStore) CountAdmins() (int, error) {
	var cnt int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM users WHERE role = ?`, model.RoleAdmin).Scan(&cnt)
	return cnt, err
}

// CreateUser 向 users 表插入新账号，拦截唯一键冲突并映射为 ErrDuplicateUsername。
func (s *SQLiteStore) CreateUser(username, passwordHash, role string) (int64, error) {
	res, err := s.db.Exec(
		`INSERT INTO users (username, password_hash, role) VALUES (?, ?, ?)`,
		username, passwordHash, role,
	)
	if err != nil {
		// 将 SQLite 底层 UNIQUE constraint failed 转换为领域级哨兵错误
		if isUniqueConstraintErr(err, "username") {
			return 0, ErrDuplicateUsername
		}
		return 0, err
	}
	return res.LastInsertId()
}

// GetUserByUsername 按唯一用户名查询用户信息，未命中时返回 ErrNotFound。
func (s *SQLiteStore) GetUserByUsername(username string) (model.User, error) {
	// 显式按契约字段顺序投影，避免使用 SELECT * 引发后续列增删错位
	return s.scanUser(`SELECT id, username, password_hash, role, api_token_hash, created_at FROM users WHERE username = ?`, username)
}

// GetUserByID 按主键读取用户信息。
func (s *SQLiteStore) GetUserByID(id int64) (model.User, error) {
	// 会话鉴权时按主键重新查库，确保角色与令牌哈希状态实时同步
	return s.scanUser(`SELECT id, username, password_hash, role, api_token_hash, created_at FROM users WHERE id = ?`, id)
}

// UpdateUserAPITokenHash 更新指定用户的个人 MCP 访问令牌 SHA-256 摘要。
func (s *SQLiteStore) UpdateUserAPITokenHash(userID int64, tokenHash string) error {
	// 覆盖写入新哈希，使此前签发的旧明文 MCP 令牌立即失效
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

// GetUserByAPITokenHash 凭令牌摘要定位对应用户；空摘要直接拦截并返回 ErrNotFound。
func (s *SQLiteStore) GetUserByAPITokenHash(tokenHash string) (model.User, error) {
	// 重要：库中 api_token_hash 默认空串 ''，必须提前拦截空串以防止匿名误命中未配置令牌的用户
	if strings.TrimSpace(tokenHash) == "" {
		return model.User{}, ErrNotFound
	}
	return s.scanUser(
		`SELECT id, username, password_hash, role, api_token_hash, created_at FROM users WHERE api_token_hash = ?`,
		tokenHash,
	)
}

// scanUser 复用的单行用户扫描辅助函数，统一映射 sql.ErrNoRows 到 ErrNotFound。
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

// ListSubjects 查询全量科目列表，并左连接统计各科目当前处于 PUBLISHED 状态的题量。
func (s *SQLiteStore) ListSubjects() ([]model.Subject, error) {
	// 注意：采用 LEFT JOIN 与条件聚合 COUNT(CASE WHEN ...) 保证零题目科目依然展示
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

// CreateSubject 新增课程科目，捕获唯一名称冲突并映射返回 ErrDuplicateSubject。
func (s *SQLiteStore) CreateSubject(name, description string) (int64, error) {
	// 参数化绑定防 SQL 注入，同时依赖 subjects.name UNIQUE 约束兜底并发重名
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

// ListPublishedQuestions 按可选科目与题型筛选公域已上架题目（严格按 id 升序）。
// 利用复合索引 idx_questions_subject_type 加速查询。
func (s *SQLiteStore) ListPublishedQuestions(subjectID int64, qType string) ([]model.Question, error) {
	// 仅筛选 PUBLISHED 状态，彻底隔离未审核草稿（ARCHIVED）向公域暴露
	query := `
SELECT q.id, q.subject_id, s.name, q.q_type, q.stem,
       q.option_a, q.option_b, q.option_c, q.option_d,
       q.correct_answer, q.explanation, q.status, q.created_at
FROM questions q
JOIN subjects s ON q.subject_id = s.id
WHERE q.status = 'PUBLISHED'`

	var args []any
	// 动态追加可选过滤条件时同步使用 ? 占位符追加参数
	if subjectID > 0 {
		query += ` AND q.subject_id = ?`
		args = append(args, subjectID)
	}
	if qType != "" {
		query += ` AND q.q_type = ?`
		args = append(args, qType)
	}
	// 固定按 id 升序输出，保证逐题刷题页 NextQID 游标计算稳定
	query += ` ORDER BY q.id ASC`

	return s.queryQuestions(query, args...)
}

// ListAllQuestionsForAdmin 查询管理后台题目清单（按最新录入倒序展示含下架草稿）。
func (s *SQLiteStore) ListAllQuestionsForAdmin(subjectID int64) ([]model.Question, error) {
	// 后台按主键倒序排列，便于管理员优先审核最新 MCP 草稿或刚录入试题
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

// queryQuestions 执行题目集合查询并扫描为 Question 切片。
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

// GetQuestionByID 按主键查询单题详细信息，不存在时返回 ErrNotFound。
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

// CreateQuestion 向 questions 表写入单道新题，默认自动上架为 PUBLISHED。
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

// UpdateQuestionStatus 执行题目软上下架状态迁移，严禁物理删除以保历史错题完整性。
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

// BatchImportQuestions 在单个显式事务中批量建科并导入题目（等价存储过程）。
// 若任一条目插入失败则立即回滚整批操作，确保题目与新增科目均不残留脏数据。
func (s *SQLiteStore) BatchImportQuestions(items []model.ImportQuestionItem, defaultStatus string) (int, error) {
	if defaultStatus != model.QuestionStatusPublished && defaultStatus != model.QuestionStatusArchived {
		return 0, fmt.Errorf("非法的批量导入目标状态: %s", defaultStatus)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	// defer 回滚仅在 Commit 前提前退出时实际生效；Commit 成功后自动空转无副作用
	defer func() {
		_ = tx.Rollback()
	}()

	// 事务内缓存科目名到主键的映射，减少重复 SQLite 查询开销
	subjectIDs := make(map[string]int64)
	imported := 0

	// 逐题写入：优先复用事务内已建科目缓存，任一 SQL 约束失败立即返回触发 defer Rollback
	for _, it := range items {
		subName := strings.TrimSpace(it.Subject)
		subID, ok := subjectIDs[subName]
		if !ok {
			// 科目尚不存在时自动在同事务内建科，保证回滚时新增科目一并撤销
			subID, err = getOrCreateSubjectTx(tx, subName)
			if err != nil {
				return 0, err
			}
			subjectIDs[subName] = subID
		}

		// 按调用方指定状态（后台导出=PUBLISHED，MCP AI 草稿=ARCHIVED）插入题目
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

	// 全批题目均顺利落库后统一提交事务，实现全成功或全回滚语义
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return imported, nil
}

// getOrCreateSubjectTx 在给定事务内查找或新建科目记录。
func getOrCreateSubjectTx(tx *sql.Tx, name string) (int64, error) {
	var id int64
	err := tx.QueryRow(`SELECT id FROM subjects WHERE name = ?`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	// 仅在记录确不存在时执行新建，其他底层 I/O 错误直接上抛触发回滚
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := tx.Exec(`INSERT INTO subjects (name, description) VALUES (?, '')`, name)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// InsertAnswerRecord 在事务中原子校验题目状态为 PUBLISHED 后写入个人作答流水。
// 该插入动作会在 SQLite 引擎内自动触发 trg_auto_wrong_book 或 trg_auto_master_wrong。
func (s *SQLiteStore) InsertAnswerRecord(userID, questionID int64, userAnswer string, isCorrect bool) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	// 先检查题目存在性与发布状态，阻断对已下架或草稿题目的新提交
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

	// 将布尔结果转换为符合 CHECK (is_correct IN (0, 1)) 的整型标志
	correctInt := 0
	if isCorrect {
		correctInt = 1
	}

	// 写入作答流水，SQLite 内核随后在同一事务上下文激活对称触发器更新 wrong_book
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

// GetAnswerRecordByID 强制携带 user_id 条件读取作答流水，防范跨账号 IDOR 水平越权。
func (s *SQLiteStore) GetAnswerRecordByID(userID, recordID int64) (model.AnswerRecord, error) {
	var rec model.AnswerRecord
	var isCorr int
	// 同时匹配 id=? 与 user_id=?：即使猜中流水号也绝不能读取他人答题记录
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
	// 将数据库整型标记（0/1）还原为 Go 布尔类型
	rec.IsCorrect = isCorr == 1
	return rec, nil
}

// ListUserWrongQuestions 通过视图 v_user_wrong_questions 按 user_id 隔离查询待巩固错题。
func (s *SQLiteStore) ListUserWrongQuestions(userID int64) ([]model.WrongQuestionItem, error) {
	// 视图已在数据库层预过滤 wrong_book.status = 'ACTIVE' 并联表带出科目与题干信息
	// 按最近出错时间倒序、同时间按题号升序排列，便于优先复习近期错题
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
		// 逐列扫描视图投影结果，包含 question_status 以便页面拦截已下架题目重刷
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

// MarkWrongQuestionMastered 凭 user_id 归属过滤将本人待巩固错题置为 MASTERED。
func (s *SQLiteStore) MarkWrongQuestionMastered(userID, questionID int64) error {
	// 限定 status = 'ACTIVE'，避免重复消错或越权修改他人错题记录
	res, err := s.db.Exec(
		`UPDATE wrong_book
         SET status = 'MASTERED', updated_at = datetime('now', 'localtime')
         WHERE user_id = ? AND question_id = ? AND status = 'ACTIVE'`,
		userID, questionID,
	)
	if err != nil {
		return err
	}
	// 受影响行数为 0 说明目标错题不存在、已掌握或不属于当前用户
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListUserSubjectStats 通过视图 v_subject_stats 查询指定用户各科作答次数与正确率。
func (s *SQLiteStore) ListUserSubjectStats(userID int64) ([]model.SubjectStat, error) {
	// 直接查询数据库聚合视图（已按 user_id, subject_id 预计算作答数、正确数与百分比）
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

// isUniqueConstraintErr 识别 SQLite 返回的唯一约束异常并定位所属字段名。
func isUniqueConstraintErr(err error, col string) bool {
	msg := err.Error()
	// SQLite 唯一冲突标准报错格式为 "UNIQUE constraint failed: <table>.<column>"
	return strings.Contains(msg, "UNIQUE constraint failed") && strings.Contains(msg, col)
}
