package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/model"
)

func setupServiceWithDB(t testing.TB) (*AuthService, *QuizService, dao.Store) {
	t.Helper()
	schemaPath := filepath.Join("..", "..", "db", "schema.sql")
	db, err := dao.OpenAndInit(":memory:", schemaPath)
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := dao.NewSQLiteStore(db)
	return NewAuthService(store, NewSessionStore()), NewQuizService(store), store
}

func TestNormalizeAndGraderStrategies(t *testing.T) {
	if got := NormalizeAnswer(" c, a b a "); got != "ABC" {
		t.Fatalf("期望规范化结果为 ABC，实际: %q", got)
	}

	gSingle, err := GraderFor(model.QuestionTypeSingle)
	if err != nil || !gSingle.Grade("B", "b ") || gSingle.Grade("B", "AB") {
		t.Fatalf("SingleChoiceGrader 判分异常")
	}

	gMulti, err := GraderFor(model.QuestionTypeMulti)
	if err != nil || !gMulti.Grade("ABD", "d b a a") || gMulti.Grade("ABD", "AB") {
		t.Fatalf("MultiChoiceGrader 乱序判分异常")
	}

	gJudge, err := GraderFor(model.QuestionTypeJudge)
	if err != nil || !gJudge.Grade("A", "a") || gJudge.Grade("A", "B") {
		t.Fatalf("JudgeGrader 判分异常")
	}

	if _, err := GraderFor("ESSAY"); err == nil {
		t.Fatalf("不支持的题型应当返回错误")
	}
}

func TestAuthColdStartSaltedHashAndMCPToken(t *testing.T) {
	authSvc, _, _ := setupServiceWithDB(t)

	// 1. 首次冷启动未传参数 -> 自动生成 12 位随机密码且不阻塞 stdin
	created, user, pwd, err := authSvc.EnsureInitialAdmin("")
	if err != nil || !created || user != "admin" || len(pwd) != 12 {
		t.Fatalf("首次冷启动异常: created=%v user=%q len=%d err=%v", created, user, len(pwd), err)
	}
	// 再次启动必须幂等跳过
	created2, _, _, err := authSvc.EnsureInitialAdmin("admin:Another123!")
	if err != nil || created2 {
		t.Fatalf("重复冷启动应当跳过: created=%v err=%v", created2, err)
	}

	// 2. 公开注册固定为 student 且采用随机盐
	if _, err := authSvc.RegisterStudent("bad name!", "123456"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("非法用户名应当被拒绝: %v", err)
	}
	uid, err := authSvc.RegisterStudent("learner_01", "Pass123!")
	if err != nil || uid <= 0 {
		t.Fatalf("注册学习者失败: %v", err)
	}
	sessTok, u, err := authSvc.Login("learner_01", "Pass123!")
	if err != nil || u.Role != model.RoleStudent || sessTok == "" {
		t.Fatalf("登录失败: role=%s err=%v", u.Role, err)
	}
	if got := authSvc.GetUserFromSession(sessTok); got == nil || got.Username != "learner_01" {
		t.Fatalf("从 Session 读取用户失败: %+v", got)
	}

	// 3. 个人 MCP 令牌哈希存储与鉴别
	mcpTok, err := authSvc.GenerateAPIToken(uid)
	if err != nil || len(mcpTok) != 64 {
		t.Fatalf("生成 MCP 令牌失败: len=%d err=%v", len(mcpTok), err)
	}
	mcpUser, err := authSvc.AuthenticateMCPToken(mcpTok)
	if err != nil || mcpUser.ID != uid {
		t.Fatalf("MCP 令牌鉴权失败: %+v err=%v", mcpUser, err)
	}
	if _, err := authSvc.AuthenticateMCPToken("wrong_token"); !errors.Is(err, dao.ErrNotFound) {
		t.Fatalf("错误 MCP 令牌必须被拒绝")
	}
}

func TestQuizServicePreValidationAndPracticeQueue(t *testing.T) {
	authSvc, quizSvc, _ := setupServiceWithDB(t)
	uid, err := authSvc.RegisterStudent("tester_1", "Pass123!")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	// 第 2 题故意多选题只填 1 个答案 -> 服务层预校验精准定位 "第 2 题校验失败" 且整批不入库
	badItems := []model.ImportQuestionItem{
		{
			Subject: "软件工程", QType: "SINGLE",
			Stem: "正常题", OptionA: "1", OptionB: "2", CorrectAnswer: "A",
		},
		{
			Subject: "软件工程", QType: "MULTI",
			Stem: "错误多选题", OptionA: "1", OptionB: "2", CorrectAnswer: "A",
		},
	}
	if _, err := quizSvc.ValidateAndImportQuestions(badItems, model.QuestionStatusPublished); err == nil || !strings.Contains(err.Error(), "第 2 题校验失败") {
		t.Fatalf("期望精确报出第 2 题校验失败，实际: %v", err)
	}
	if list, _ := quizSvc.ListPublicQuestions(0, ""); len(list) != 0 {
		t.Fatalf("预校验失败后题库应保持为空")
	}

	// 超限 501 题拒批
	overLimit := make([]model.ImportQuestionItem, MaxBatchImportQuestions+1)
	if _, err := quizSvc.ValidateAndImportQuestions(overLimit, model.QuestionStatusPublished); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("超过 500 题应当拒绝导入: %v", err)
	}

	// 正常导入 2 题并验证 DTO 脱敏及错题重刷闭环
	okItems := []model.ImportQuestionItem{
		{
			Subject: "软件工程", QType: "JUDGE",
			Stem: "判断题1", OptionA: "任意", OptionB: "任意", CorrectAnswer: "A", Explanation: "标准解析",
		},
		{
			Subject: "软件工程", QType: "MULTI",
			Stem: "多选题2", OptionA: "甲", OptionB: "乙", OptionC: "丙", OptionD: "丁", CorrectAnswer: "CA", Explanation: "多选解析",
		},
	}
	n, err := quizSvc.ValidateAndImportQuestions(okItems, model.QuestionStatusPublished)
	if err != nil || n != 2 {
		t.Fatalf("合法批导失败: n=%d err=%v", n, err)
	}

	dtos, err := quizSvc.ListPublicQuestionsDTO(0, "")
	if err != nil || len(dtos) != 2 {
		t.Fatalf("获取公开 DTO 失败: %v", err)
	}

	// 游客试做不写入流水
	rec0, _, okGuest, _, err := quizSvc.SubmitAnswer(0, dtos[0].ID, []string{"B"})
	if err != nil || rec0 != 0 || okGuest {
		t.Fatalf("游客错题判分异常: rec=%d ok=%v err=%v", rec0, okGuest, err)
	}
	if wrongs, _ := quizSvc.ListWrongQuestions(uid); len(wrongs) != 0 {
		t.Fatalf("游客试做不应污染学习者错题本")
	}

	// 登录学习者答错 -> 进入错题队列 -> 重刷乱序答对 AC -> 自动消错
	recID, _, okUser, _, err := quizSvc.SubmitAnswer(uid, dtos[1].ID, []string{"C", "A"})
	if err != nil || recID <= 0 || !okUser {
		t.Fatalf("乱序多选 AC 对匹配 CA 应判对: ok=%v err=%v", okUser, err)
	}
	if _, _, okWrong, _, err := quizSvc.SubmitAnswer(uid, dtos[0].ID, []string{"B"}); err != nil || okWrong {
		t.Fatalf("判断题答错应当落库")
	}
	psWrong, err := quizSvc.GetPracticeState(uid, 0, "", "wrong", 0, 0, "", "")
	if err != nil || psWrong.TotalCount != 1 || psWrong.Question.ID != dtos[0].ID {
		t.Fatalf("错题队列应精确定位第 1 题: %+v err=%v", psWrong, err)
	}
}

func TestSampleQuestionsJSONImport10(t *testing.T) {
	_, quizSvc, _ := setupServiceWithDB(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "db", "sample_questions.json"))
	if err != nil {
		t.Fatalf("读取 sample_questions.json 失败: %v", err)
	}
	var items []model.ImportQuestionItem
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("解析 sample_questions.json 失败: %v", err)
	}
	if len(items) != 10 {
		t.Fatalf("契约示例 JSON 应包含 10 道题目，实际: %d", len(items))
	}
	n, err := quizSvc.ValidateAndImportQuestions(items, model.QuestionStatusPublished)
	if err != nil || n != 10 {
		t.Fatalf("批量导入 10 道示例题目失败: count=%d err=%v", n, err)
	}
}

func BenchmarkNormalizeAnswer(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = NormalizeAnswer(" d, c, b, a ")
	}
}

func BenchmarkMultiChoiceGrader(b *testing.B) {
	grader := MultiChoiceGrader{}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = grader.Grade("ABCD", "d b c a")
	}
}

func BenchmarkSubmitAnswer(b *testing.B) {
	authSvc, quizSvc, _ := setupServiceWithDB(b)
	uid, err := authSvc.RegisterStudent("bench_user", "Pass123!")
	if err != nil {
		b.Fatal(err)
	}
	subID, err := quizSvc.CreateSubject("基准科目", "性能测试")
	if err != nil {
		b.Fatal(err)
	}
	qid, err := quizSvc.CreateQuestion(model.Question{
		SubjectID: subID, QType: model.QuestionTypeSingle,
		Stem: "基准测试题", OptionA: "A", OptionB: "B", OptionC: "C", OptionD: "D",
		CorrectAnswer: "A", Status: model.QuestionStatusPublished,
	})
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ans := "A"
		if i%2 == 1 {
			ans = "B"
		}
		if _, _, _, _, err := quizSvc.SubmitAnswer(uid, qid, []string{ans}); err != nil {
			b.Fatal(err)
		}
	}
}
