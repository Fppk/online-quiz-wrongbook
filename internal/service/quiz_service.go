package service

import (
	"errors"
	"fmt"
	"strings"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/model"
)

// ============================================================================
// M04（C08）：题库浏览、PRG 判分、个人错题闭环与批量导入校验核心业务服务
// ============================================================================

// MaxBatchImportQuestions 限制单次 JSON 批量导题最多 500 题，防止超时或恶意内存占用。
const MaxBatchImportQuestions = 500

// PracticeState 汇总逐题刷题页面所需队列定位与提交后判分反馈上下文。
type PracticeState struct {
	Mode         string                  // 当前练习模式："all"（全部题库）或 "wrong"（个人错题重刷）
	Question     *model.Question         // 当前正在作答或回显结果的题目（队列为空时 nil）
	PrevQID      int64                   // 队列中上一道题目的 ID，首题固定为 0
	NextQID      int64                   // 队列中下一道题目的 ID，末题固定为 0
	QueueIDs     []int64                 // 当前队列有序题号列表，供交互式答题卡直跳使用
	TotalCount   int                     // 当前筛选条件下可练习题目总数
	CurrentIndex int                     // 当前题在队列中的 1-based 序号
	SubmitResult *model.SubmitResultView // 非 nil 时表示 PRG 重定向后的判分反馈结果
}

// StatsSummary 汇总学习者全局作答统计 KPI 指标。
type StatsSummary struct {
	TotalAttempts    int     // 累计正式作答次数
	TotalCorrect     int     // 累计答对次数
	OverallAccuracy  float64 // 综合正确率百分比（0.0~100.0）
	ActiveWrongCount int     // 当前待巩固错题数
	SubjectCount     int     // 已参与练习科目数
}

// QuizService 封装除认证以外全部核心领域业务流程。
type QuizService struct {
	store dao.Store
}

// NewQuizService 创建依赖抽象仓储接口 dao.Store 的题库业务服务。
func NewQuizService(store dao.Store) *QuizService {
	return &QuizService{store: store}
}

// ListSubjects 返回全量学科科目及其当前已上架题量统计。
func (s *QuizService) ListSubjects() ([]model.Subject, error) {
	return s.store.ListSubjects()
}

// CreateSubject 校验科目名非空后写入科目表，重名由 DAO 映射 ErrDuplicateSubject。
func (s *QuizService) CreateSubject(name, description string) (int64, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" {
		return 0, fmt.Errorf("%w: 科目名称不能为空", ErrInvalidInput)
	}
	return s.store.CreateSubject(name, description)
}

// ListPublicQuestions 按可选科目和题型过滤公域已上架题目（严格按 ID 升序）。
func (s *QuizService) ListPublicQuestions(subjectID int64, qType string) ([]model.Question, error) {
	qType = normalizeOptionalQType(qType)
	return s.store.ListPublishedQuestions(subjectID, qType)
}

// ListPublicQuestionsDTO 返回经过 ToPublicDTO 脱敏过滤的公开 JSON 数组。
// 绝不向外返回标准答案或解析文本。
func (s *QuizService) ListPublicQuestionsDTO(subjectID int64, qType string) ([]model.PublicQuestionDTO, error) {
	questions, err := s.ListPublicQuestions(subjectID, qType)
	if err != nil {
		return nil, err
	}
	dtos := make([]model.PublicQuestionDTO, 0, len(questions))
	for _, q := range questions {
		dtos = append(dtos, q.ToPublicDTO())
	}
	return dtos, nil
}

// GetPracticeState 计算当前逐题刷题队列位置，并组装 PRG 判分结果卡片（若携带反馈参数）。
func (s *QuizService) GetPracticeState(
	userID, subjectID int64,
	qType, mode string,
	qid, recordID int64,
	guestAns, guestOK string,
) (PracticeState, error) {
	if mode != "wrong" {
		mode = "all"
	}

	queue, err := s.buildPracticeQueue(userID, subjectID, qType, mode)
	if err != nil {
		return PracticeState{Mode: mode}, err
	}

	state := PracticeState{
		Mode:       mode,
		TotalCount: len(queue),
	}
	if len(queue) == 0 {
		return state, nil
	}

	// 若 URL 未指定 qid 或指定题不在队列中，默认定位第 1 题
	idx := 0
	if qid > 0 {
		for i, item := range queue {
			if item.ID == qid {
				idx = i
				break
			}
		}
	}

	current := queue[idx]
	state.Question = &current
	state.CurrentIndex = idx + 1
	if idx > 0 {
		state.PrevQID = queue[idx-1].ID
	}
	if idx+1 < len(queue) {
		state.NextQID = queue[idx+1].ID
	}
	state.QueueIDs = make([]int64, 0, len(queue))
	for _, item := range queue {
		state.QueueIDs = append(state.QueueIDs, item.ID)
	}

	state.SubmitResult = s.resolveSubmitResult(userID, &current, recordID, guestAns, guestOK)
	return state, nil
}

// buildPracticeQueue 根据模式（公开刷题 vs 错题重刷）构造有序题集。
func (s *QuizService) buildPracticeQueue(userID, subjectID int64, qType, mode string) ([]model.Question, error) {
	if mode != "wrong" {
		return s.ListPublicQuestions(subjectID, qType)
	}
	if userID <= 0 {
		return nil, nil
	}
	wrongs, err := s.store.ListUserWrongQuestions(userID)
	if err != nil {
		return nil, err
	}
	var queue []model.Question
	for _, w := range wrongs {
		// 仅允许对仍然处于 PUBLISHED 状态的错题继续重刷，已下架题仅在错题本回顾
		if w.QuestionStatus != model.QuestionStatusPublished {
			continue
		}
		q, err := s.store.GetQuestionByID(w.QuestionID)
		if err != nil {
			continue
		}
		if subjectID > 0 && q.SubjectID != subjectID {
			continue
		}
		if qt := normalizeOptionalQType(qType); qt != "" && q.QType != qt {
			continue
		}
		queue = append(queue, q)
	}
	return queue, nil
}

// resolveSubmitResult 按已登录（校验归属后的 record_id）或游客（guest_ok）还原判分反馈视图。
func (s *QuizService) resolveSubmitResult(
	userID int64,
	current *model.Question,
	recordID int64,
	guestAns, guestOK string,
) *model.SubmitResultView {
	if recordID > 0 && userID > 0 {
		// 必须由当前 userID 校验记录归属，避免他人篡改 record_id 参数偷窥答案
		rec, err := s.store.GetAnswerRecordByID(userID, recordID)
		if err == nil && rec.QuestionID == current.ID {
			return &model.SubmitResultView{
				UserAnswer:    rec.UserAnswer,
				IsCorrect:     rec.IsCorrect,
				CorrectAnswer: current.CorrectAnswer,
				Explanation:   current.Explanation,
				SavedToDB:     true,
			}
		}
	}
	if guestOK == "0" || guestOK == "1" {
		return &model.SubmitResultView{
			UserAnswer:    NormalizeAnswer(guestAns),
			IsCorrect:     guestOK == "1",
			CorrectAnswer: current.CorrectAnswer,
			Explanation:   current.Explanation,
			SavedToDB:     false,
		}
	}
	return nil
}

// SubmitAnswer 执行提交校验、策略判分及条件持久化：
// 1. 若目标题目已下架（ARCHIVED），立即返回 ErrQuestionArchived；
// 2. 通过 GraderFor 工厂获取题型策略并结合 NormalizeAnswer 判分；
// 3. 登录用户写入 answer_records 并激活双触发器错题闭环；游客跳过写库仅返回判分结果。
func (s *QuizService) SubmitAnswer(
	userID, questionID int64,
	rawAnswers []string,
) (recordID int64, normAns string, isCorrect bool, q model.Question, err error) {
	// 第 1 步：读取目标题目并校验仍处于已上架 PUBLISHED 状态
	q, err = s.store.GetQuestionByID(questionID)
	if err != nil {
		return 0, "", false, model.Question{}, err
	}
	if q.Status != model.QuestionStatusPublished {
		return 0, "", false, model.Question{}, dao.ErrQuestionArchived
	}

	// 第 2 步：按题型从策略注册表匹配判分器，并合并规范化提交答案
	grader, err := GraderFor(q.QType)
	if err != nil {
		return 0, "", false, model.Question{}, err
	}
	normAns = JoinAndNormalizeAnswers(rawAnswers)
	if normAns == "" {
		return 0, "", false, model.Question{}, fmt.Errorf("%w: 请至少选择一个作答选项", ErrInvalidInput)
	}
	isCorrect = grader.Grade(q.CorrectAnswer, normAns)

	// 第 3 步：仅登录学习者写入作答流水，自动触发数据库错题增改或消错闭环
	if userID > 0 {
		recordID, err = s.store.InsertAnswerRecord(userID, questionID, normAns, isCorrect)
		if err != nil {
			return 0, "", false, model.Question{}, err
		}
	}
	return recordID, normAns, isCorrect, q, nil
}

// ListWrongQuestions 查询指定用户当前处于 ACTIVE 状态的待巩固错题视图。
func (s *QuizService) ListWrongQuestions(userID int64) ([]model.WrongQuestionItem, error) {
	// 严格透传调用方认证后的 userID，禁止跨用户读取错题数据
	return s.store.ListUserWrongQuestions(userID)
}

// MarkWrongMastered 将指定用户本人错题本中的题目手动标记为已掌握。
func (s *QuizService) MarkWrongMastered(userID, questionID int64) error {
	// DAO 层将同步检查 user_id 归属与当前 ACTIVE 状态
	return s.store.MarkWrongQuestionMastered(userID, questionID)
}

// GetUserSubjectStats 查询指定用户各科目累计答题数与正确率。
func (s *QuizService) GetUserSubjectStats(userID int64) ([]model.SubjectStat, error) {
	// 数据源直接来自 3NF 聚合视图 v_subject_stats
	return s.store.ListUserSubjectStats(userID)
}

// ListAdminQuestions 查询管理后台全部题目（含 PUBLISHED 与 ARCHIVED 状态）。
func (s *QuizService) ListAdminQuestions(subjectID int64) ([]model.Question, error) {
	return s.store.ListAllQuestionsForAdmin(subjectID)
}

// CreateQuestion 校验单道新题字段合法性并规范化后写入题库。
func (s *QuizService) CreateQuestion(q model.Question) (int64, error) {
	if q.SubjectID <= 0 {
		return 0, fmt.Errorf("%w: 请选择所属科目", ErrInvalidInput)
	}
	// 复用统一的题目字段预校验与答案规范化逻辑，避免单题与批导校验口径分叉
	normalized, err := validateAndNormalizeQuestionFields(model.ImportQuestionItem{
		Subject:       "_direct",
		QType:         q.QType,
		Stem:          q.Stem,
		OptionA:       q.OptionA,
		OptionB:       q.OptionB,
		OptionC:       q.OptionC,
		OptionD:       q.OptionD,
		CorrectAnswer: q.CorrectAnswer,
		Explanation:   q.Explanation,
	})
	if err != nil {
		return 0, err
	}

	// 将清洗规范后的选项列与答案写回实体，缺省默认直接上架 PUBLISHED
	q.QType = normalized.QType
	q.Stem = normalized.Stem
	q.OptionA = normalized.OptionA
	q.OptionB = normalized.OptionB
	q.OptionC = normalized.OptionC
	q.OptionD = normalized.OptionD
	q.CorrectAnswer = normalized.CorrectAnswer
	q.Explanation = normalized.Explanation
	if q.Status == "" {
		q.Status = model.QuestionStatusPublished
	}
	return s.store.CreateQuestion(q)
}

// UpdateQuestionStatus 执行题目 PUBLISHED 与 ARCHIVED 软状态切换。
func (s *QuizService) UpdateQuestionStatus(id int64, status string) error {
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != model.QuestionStatusPublished && status != model.QuestionStatusArchived {
		return fmt.Errorf("%w: 状态必须为 PUBLISHED 或 ARCHIVED", ErrInvalidInput)
	}
	return s.store.UpdateQuestionStatus(id, status)
}

// ValidateAndImportQuestions 执行批量导题两阶段提交守门：
// 阶段一（业务预校验）：校验题目总数 <=500，并按题号逐题检查格式与选项一致性；
// 若第 N 题校验失败立即终止并报错，绝不开启数据库事务；
// 阶段二（事务原子写入）：全量通过后交由 BatchImportQuestions 在单个 Tx 中写入 targetStatus 状态。
func (s *QuizService) ValidateAndImportQuestions(items []model.ImportQuestionItem, targetStatus string) (int, error) {
	if len(items) == 0 {
		return 0, fmt.Errorf("%w: 导入列表不能为空", ErrInvalidInput)
	}
	if len(items) > MaxBatchImportQuestions {
		return 0, fmt.Errorf("%w: 单次最多导入 %d 道题目", ErrInvalidInput, MaxBatchImportQuestions)
	}

	// 逐题执行预校验并构建清洗后的切片，第 N 题错误直接定位到具体序号（1-based）
	cleanItems := make([]model.ImportQuestionItem, 0, len(items))
	for i, raw := range items {
		norm, err := validateAndNormalizeQuestionFields(raw)
		if err != nil {
			return 0, fmt.Errorf("第 %d 题校验失败：%w", i+1, err)
		}
		cleanItems = append(cleanItems, norm)
	}
	// 全部校验无误后方才进入单事务批量写入
	return s.store.BatchImportQuestions(cleanItems, targetStatus)
}

// validateAndNormalizeQuestionFields 统一校验单题的科目、题型、非空选项与标准答案格式，
// 供单题录入、管理员 JSON 批导与 MCP 草稿导题共用。
func validateAndNormalizeQuestionFields(raw model.ImportQuestionItem) (model.ImportQuestionItem, error) {
	sub := strings.TrimSpace(raw.Subject)
	qType := strings.ToUpper(strings.TrimSpace(raw.QType))
	stem := strings.TrimSpace(raw.Stem)
	optA := strings.TrimSpace(raw.OptionA)
	optB := strings.TrimSpace(raw.OptionB)
	optC := strings.TrimSpace(raw.OptionC)
	optD := strings.TrimSpace(raw.OptionD)
	ans := NormalizeAnswer(raw.CorrectAnswer)
	exp := strings.TrimSpace(raw.Explanation)

	if sub == "" {
		return raw, errors.New("所属科目不能为空")
	}
	if stem == "" {
		return raw, errors.New("题干不能为空")
	}

	switch qType {
	case model.QuestionTypeSingle:
		// 单选题（SINGLE）：至少填写前两项且标准答案必须唯一指向单个非空选项
		if optA == "" || optB == "" {
			return raw, errors.New("单选题至少须填写选项 A 与选项 B")
		}
		if len(ans) != 1 || !hasOptionContent(ans[0], optA, optB, optC, optD) {
			return raw, errors.New("单选题答案须为单个非空选项（A-D）")
		}
	case model.QuestionTypeMulti:
		// 多选题（MULTI）：至少 2 个有效答案字母，且答案涉及的每个选项列均不得为空
		if optA == "" || optB == "" {
			return raw, errors.New("多选题至少须填写选项 A 与选项 B")
		}
		if len(ans) < 2 {
			return raw, errors.New("多选题标准答案至少须包含 2 个选项")
		}
		for i := 0; i < len(ans); i++ {
			if !hasOptionContent(ans[i], optA, optB, optC, optD) {
				return raw, fmt.Errorf("答案包含空选项 %c", ans[i])
			}
		}
	case model.QuestionTypeJudge:
		// 判断题（JUDGE）：契约强制固定选项文案为“正确/错误”并清空 C/D 列
		optA, optB, optC, optD = "正确", "错误", "", ""
		if ans != "A" && ans != "B" {
			return raw, errors.New("判断题标准答案须为 A（正确）或 B（错误）")
		}
	default:
		return raw, fmt.Errorf("未知题型 %q，仅支持 SINGLE/MULTI/JUDGE", raw.QType)
	}

	return model.ImportQuestionItem{
		Subject:       sub,
		QType:         qType,
		Stem:          stem,
		OptionA:       optA,
		OptionB:       optB,
		OptionC:       optC,
		OptionD:       optD,
		CorrectAnswer: ans,
		Explanation:   exp,
	}, nil
}

// hasOptionContent 检查指定答案字母（A-D）对应的选项文本列是否非空。
func hasOptionContent(letter byte, a, b, c, d string) bool {
	switch letter {
	case 'A':
		return a != ""
	case 'B':
		return b != ""
	case 'C':
		return c != ""
	case 'D':
		return d != ""
	default:
		return false
	}
}

// normalizeOptionalQType 标准化列表筛选时的可选题型参数，非约定值视为全部（""）。
func normalizeOptionalQType(qType string) string {
	up := strings.ToUpper(strings.TrimSpace(qType))
	switch up {
	case model.QuestionTypeSingle, model.QuestionTypeMulti, model.QuestionTypeJudge:
		return up
	default:
		return ""
	}
}

// FilterQuestionsByKeyword 与按关键字/状态筛选题目列表，保持原有切片顺序。
// 不扩展 DAO 接口，纯内存过滤支撑首页目录与管理后台即时检索。
func FilterQuestionsByKeyword(list []model.Question, status, keyword string) []model.Question {
	normStatus := strings.ToUpper(strings.TrimSpace(status))
	if normStatus != model.QuestionStatusPublished && normStatus != model.QuestionStatusArchived {
		normStatus = ""
	}
	kw := strings.ToLower(strings.TrimSpace(keyword))
	if normStatus == "" && kw == "" {
		return list
	}
	out := make([]model.Question, 0, len(list))
	for _, q := range list {
		if normStatus != "" && q.Status != normStatus {
			continue
		}
		if kw != "" {
			stem := strings.ToLower(q.Stem)
			sub := strings.ToLower(q.SubjectName)
			exp := strings.ToLower(q.Explanation)
			if !strings.Contains(stem, kw) && !strings.Contains(sub, kw) && !strings.Contains(exp, kw) {
				continue
			}
		}
		out = append(out, q)
	}
	return out
}

// FilterWrongItems 按科目名称与关键字过滤个人待巩固错题列表。
func FilterWrongItems(items []model.WrongQuestionItem, subjectName, keyword string) []model.WrongQuestionItem {
	sub := strings.TrimSpace(subjectName)
	kw := strings.ToLower(strings.TrimSpace(keyword))
	if sub == "" && kw == "" {
		return items
	}
	out := make([]model.WrongQuestionItem, 0, len(items))
	for _, it := range items {
		if sub != "" && it.SubjectName != sub {
			continue
		}
		if kw != "" {
			if !strings.Contains(strings.ToLower(it.Stem), kw) &&
				!strings.Contains(strings.ToLower(it.SubjectName), kw) &&
				!strings.Contains(strings.ToLower(it.Explanation), kw) {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// ComputeStatsSummary 从分科目统计聚合出学习者总体练习 KPI 概览。
func ComputeStatsSummary(stats []model.SubjectStat, activeWrongCount int) StatsSummary {
	summary := StatsSummary{
		ActiveWrongCount: activeWrongCount,
		SubjectCount:     len(stats),
	}
	for _, st := range stats {
		summary.TotalAttempts += st.TotalAttempts
		summary.TotalCorrect += st.CorrectCount
	}
	if summary.TotalAttempts > 0 {
		summary.OverallAccuracy = float64(summary.TotalCorrect) * 100.0 / float64(summary.TotalAttempts)
	}
	return summary
}
