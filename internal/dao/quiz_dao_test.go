package dao

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"online-quiz-wrongbook/internal/model"
)

func setupTestStore(t *testing.T) (*SQLiteStore, *sql.DB) {
	t.Helper()
	schemaPath := filepath.Join("..", "..", "db", "schema.sql")
	db, err := OpenAndInit(":memory:", schemaPath)
	if err != nil {
		t.Fatalf("初始化内存库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewSQLiteStore(db), db
}

func TestDAOConstraintsTriggersViewsAndOwnership(t *testing.T) {
	store, db := setupTestStore(t)

	// 1. 唯一用户与唯一科目哨兵错误拦截
	u1, err := store.CreateUser("alice_1", "salt$hash1", model.RoleStudent)
	if err != nil {
		t.Fatalf("创建用户 u1 失败: %v", err)
	}
	u2, err := store.CreateUser("bob_2", "salt$hash2", model.RoleStudent)
	if err != nil {
		t.Fatalf("创建用户 u2 失败: %v", err)
	}
	if _, err := store.CreateUser("alice_1", "salt$dup", model.RoleStudent); !errors.Is(err, ErrDuplicateUsername) {
		t.Fatalf("期望重名返回 ErrDuplicateUsername，实际: %v", err)
	}

	subID, err := store.CreateSubject("软件工程", "核心课程")
	if err != nil {
		t.Fatalf("创建科目失败: %v", err)
	}
	if _, err := store.CreateSubject("软件工程", "重复"); !errors.Is(err, ErrDuplicateSubject) {
		t.Fatalf("期望重科返回 ErrDuplicateSubject，实际: %v", err)
	}

	// 2. 空题干 CHECK 约束校验
	if _, err := db.Exec(`INSERT INTO questions (subject_id, q_type, stem, option_a, option_b, correct_answer) VALUES (?, 'SINGLE', '   ', 'A', 'B', 'A')`, subID); err == nil {
		t.Fatalf("空白题干应当被 CHECK 约束拦截")
	}

	// 3. 插入两道测试题（第 2 题后续模拟下架）
	q1, err := store.CreateQuestion(model.Question{
		SubjectID: subID, QType: model.QuestionTypeSingle,
		Stem: "题目1", OptionA: "对A", OptionB: "错B", OptionC: "错C", OptionD: "错D",
		CorrectAnswer: "A", Explanation: "解析1", Status: model.QuestionStatusPublished,
	})
	if err != nil {
		t.Fatalf("创建题目1失败: %v", err)
	}
	q2, err := store.CreateQuestion(model.Question{
		SubjectID: subID, QType: model.QuestionTypeJudge,
		Stem: "题目2", OptionA: "正确", OptionB: "错误",
		CorrectAnswer: "A", Explanation: "解析2", Status: model.QuestionStatusPublished,
	})
	if err != nil {
		t.Fatalf("创建题目2失败: %v", err)
	}

	// 外键保护：尝试直接删除存在引用的科目必须失败
	if _, err := db.Exec(`DELETE FROM subjects WHERE id = ?`, subID); err == nil {
		t.Fatalf("存在题目外键引用时不应允许物理删除科目")
	}

	// 4. 测试对称触发器闭环：u1 对 q1 答错两次 -> wrong_count=2, status=ACTIVE
	if _, err := store.InsertAnswerRecord(u1, q1, "B", false); err != nil {
		t.Fatalf("第 1 次写入答错失败: %v", err)
	}
	rec2, err := store.InsertAnswerRecord(u1, q1, "C", false)
	if err != nil {
		t.Fatalf("第 2 次写入答错失败: %v", err)
	}
	wrongItems, err := store.ListUserWrongQuestions(u1)
	if err != nil || len(wrongItems) != 1 {
		t.Fatalf("期望 u1 有 1 条 ACTIVE 错题，实际 len=%d err=%v", len(wrongItems), err)
	}
	if wrongItems[0].WrongCount != 2 || wrongItems[0].WrongStatus != model.WrongStatusActive {
		t.Fatalf("期望 wrong_count=2 status=ACTIVE，实际: %+v", wrongItems[0])
	}

	// 归属隔离校验：u2 无法读取 u1 的作答流水，也不能消错 u1 的错题
	if _, err := store.GetAnswerRecordByID(u2, rec2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("u2 不应能读取 u1 的流水记录，实际: %v", err)
	}
	if err := store.MarkWrongQuestionMastered(u2, q1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("u2 不应能修改 u1 的错题状态，实际: %v", err)
	}

	// 5. 对称触发器 2：u1 重刷 q1 答对后自动转为 MASTERED，从 v_user_wrong_questions 消失
	if _, err := store.InsertAnswerRecord(u1, q1, "A", true); err != nil {
		t.Fatalf("重刷答对写入失败: %v", err)
	}
	wrongAfterMaster, err := store.ListUserWrongQuestions(u1)
	if err != nil || len(wrongAfterMaster) != 0 {
		t.Fatalf("重刷答对后错题应自动消错为 MASTERED，实际残留: %+v", wrongAfterMaster)
	}

	// 6. v_subject_stats 统计口径校验：3 次作答 1 次正确 => 33.3%
	stats, err := store.ListUserSubjectStats(u1)
	if err != nil || len(stats) != 1 {
		t.Fatalf("获取科目统计失败: %v", err)
	}
	if stats[0].TotalAttempts != 3 || stats[0].CorrectCount != 1 || stats[0].AccuracyPct != 33.3 {
		t.Fatalf("统计口径异常: %+v", stats[0])
	}

	// 7. 软下架保护：q2 下架后禁止新提交作答，但不影响 u1 已产生的历史错题回顾
	if _, err := store.InsertAnswerRecord(u1, q2, "B", false); err != nil {
		t.Fatalf("下架前作答失败: %v", err)
	}
	if err := store.UpdateQuestionStatus(q2, model.QuestionStatusArchived); err != nil {
		t.Fatalf("下架失败: %v", err)
	}
	if _, err := store.InsertAnswerRecord(u1, q2, "A", true); !errors.Is(err, ErrQuestionArchived) {
		t.Fatalf("已下架题目不应允许新提交作答，实际: %v", err)
	}
	listAfterArchive, _ := store.ListUserWrongQuestions(u1)
	if len(listAfterArchive) != 1 || listAfterArchive[0].QuestionStatus != model.QuestionStatusArchived {
		t.Fatalf("已下架题目的历史错题记录应保留回顾状态: %+v", listAfterArchive)
	}
}

func TestBatchImportRollbackAndDraftStatus(t *testing.T) {
	store, _ := setupTestStore(t)

	// 故意在第 2 题传入空题干触发 SQLite CHECK 失败，验证整批原子回滚（第 1 题的新科目也不能留下）
	badBatch := []model.ImportQuestionItem{
		{
			Subject: "回滚测试科目", QType: "SINGLE",
			Stem: "合法第1题", OptionA: "1", OptionB: "2", CorrectAnswer: "A",
		},
		{
			Subject: "回滚测试科目", QType: "SINGLE",
			Stem: "   ", OptionA: "1", OptionB: "2", CorrectAnswer: "A",
		},
	}
	if _, err := store.BatchImportQuestions(badBatch, model.QuestionStatusPublished); err == nil {
		t.Fatalf("期望违反 CHECK 约束导致整批失败")
	}
	subs, _ := store.ListSubjects()
	if len(subs) != 0 {
		t.Fatalf("事务回滚失败，残留了科目: %+v", subs)
	}

	// 合法草稿导入应强制进入 ARCHIVED 状态且不出现在公开列表
	draftBatch := []model.ImportQuestionItem{
		{
			Subject: "离散数学", QType: "JUDGE",
			Stem: "命题逻辑中永真式与矛盾式互补。", OptionA: "正确", OptionB: "错误", CorrectAnswer: "A",
		},
	}
	n, err := store.BatchImportQuestions(draftBatch, model.QuestionStatusArchived)
	if err != nil || n != 1 {
		t.Fatalf("草稿批导失败: n=%d err=%v", n, err)
	}
	pub, _ := store.ListPublishedQuestions(0, "")
	if len(pub) != 0 {
		t.Fatalf("ARCHIVED 草稿不应暴露在公域上架列表: %+v", pub)
	}
}
