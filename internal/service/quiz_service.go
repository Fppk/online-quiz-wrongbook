package service

import (
	"errors"
	"fmt"
	"strings"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/model"
)

// MaxBatchImportQuestions 限制单次 JSON 批量导题上限以防超时或恶意大载荷。
const MaxBatchImportQuestions = 500

// PracticeState 封装逐题刷题页渲染所需全部领域状态与 PRG 判分结果。
type PracticeState struct {
	Mode         string
	Question     *model.Question
	NextQID      int64
	TotalCount   int
	CurrentIndex int
	SubmitResult *model.SubmitResultView
}

// QuizService 封装题库浏览、PRG 判分、个人错题追踪、管理员维护与预校验批量导题。
type QuizService struct {
	store dao.Store
}

// NewQuizService 创建题库与刷题核心业务服务实例。
func NewQuizService(store dao.Store) *QuizService {
	return &QuizService{store: store}
}

// ListSubjects 返回系统全量科目与当前已上架题量统计。
func (s *QuizService) ListSubjects() ([]model.Subject, error) {
	return s.store.ListSubjects()
}

// CreateSubject 新增学科科目，若名称空白则拒绝，重名由仓储映射为 ErrDuplicateSubject。
func (s *QuizService) CreateSubject(name, description string) (int64, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" {
		return 0, fmt.Errorf("%w: 科目名称不能为空", ErrInvalidInput)
	}
	return s.store.CreateSubject(name, description)
}

// ListPublicQuestions 返回按科目与题型筛选的已上架公域题目列表。
func (s *QuizService) ListPublicQuestions(subjectID int64, qType string) ([]model.Question, error) {
	qType = normalizeOptionalQType(qType)
	return s.store.ListPublishedQuestions(subjectID, qType)
}

// ListPublicQuestionsDTO 返回严格剔除标准答案与解析的只读公开 DTO 列表。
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

// GetPracticeState 按条件构造有序刷题队列并定位当前题目、NextQID 与 PRG 判分结果。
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
	if idx+1 < len(queue) {
		state.NextQID = queue[idx+1].ID
	}

	state.SubmitResult = s.resolveSubmitResult(userID, &current, recordID, guestAns, guestOK)
	return state, nil
}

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
		// 仅允许对仍处于 PUBLISHED 状态的错题执行重刷，已下架题目仅留在错题本回顾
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

func (s *QuizService) resolveSubmitResult(
	userID int64,
	current *model.Question,
	recordID int64,
	guestAns, guestOK string,
) *model.SubmitResultView {
	if recordID > 0 && userID > 0 {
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

// SubmitAnswer 校验题目上架状态后调用 Grader 策略判分；登录用户落库流水并触发错题闭环。
func (s *QuizService) SubmitAnswer(
	userID, questionID int64,
	rawAnswers []string,
) (recordID int64, normAns string, isCorrect bool, q model.Question, err error) {
	q, err = s.store.GetQuestionByID(questionID)
	if err != nil {
		return 0, "", false, model.Question{}, err
	}
	if q.Status != model.QuestionStatusPublished {
		return 0, "", false, model.Question{}, dao.ErrQuestionArchived
	}

	grader, err := GraderFor(q.QType)
	if err != nil {
		return 0, "", false, model.Question{}, err
	}
	normAns = JoinAndNormalizeAnswers(rawAnswers)
	if normAns == "" {
		return 0, "", false, model.Question{}, fmt.Errorf("%w: 请至少选择一个作答选项", ErrInvalidInput)
	}
	isCorrect = grader.Grade(q.CorrectAnswer, normAns)

	if userID > 0 {
		recordID, err = s.store.InsertAnswerRecord(userID, questionID, normAns, isCorrect)
		if err != nil {
			return 0, "", false, model.Question{}, err
		}
	}
	return recordID, normAns, isCorrect, q, nil
}

// ListWrongQuestions 查询指定用户待巩固的 ACTIVE 错题视图列表。
func (s *QuizService) ListWrongQuestions(userID int64) ([]model.WrongQuestionItem, error) {
	return s.store.ListUserWrongQuestions(userID)
}

// MarkWrongMastered 将指定用户本人错题本中的题目手动标记为已掌握。
func (s *QuizService) MarkWrongMastered(userID, questionID int64) error {
	return s.store.MarkWrongQuestionMastered(userID, questionID)
}

// GetUserSubjectStats 查询指定用户的各科目答题与正确率聚合视图。
func (s *QuizService) GetUserSubjectStats(userID int64) ([]model.SubjectStat, error) {
	return s.store.ListUserSubjectStats(userID)
}

// ListAdminQuestions 查询管理后台全部题目（含 PUBLISHED 与 ARCHIVED）。
func (s *QuizService) ListAdminQuestions(subjectID int64) ([]model.Question, error) {
	return s.store.ListAllQuestionsForAdmin(subjectID)
}

// CreateQuestion 校验并录入单道新题，规范化判断题选项列与答案格式。
func (s *QuizService) CreateQuestion(q model.Question) (int64, error) {
	if q.SubjectID <= 0 {
		return 0, fmt.Errorf("%w: 请选择所属科目", ErrInvalidInput)
	}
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

// UpdateQuestionStatus 切换题目 PUBLISHED / ARCHIVED 软状态。
func (s *QuizService) UpdateQuestionStatus(id int64, status string) error {
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != model.QuestionStatusPublished && status != model.QuestionStatusArchived {
		return fmt.Errorf("%w: 状态必须为 PUBLISHED 或 ARCHIVED", ErrInvalidInput)
	}
	return s.store.UpdateQuestionStatus(id, status)
}

// ValidateAndImportQuestions 在开启事务前执行全量预校验（<=500 题），
// 任意第 N 题不合法立即返回“第 N 题校验失败：<原因>”并拒绝整批写入。
func (s *QuizService) ValidateAndImportQuestions(items []model.ImportQuestionItem, targetStatus string) (int, error) {
	if len(items) == 0 {
		return 0, fmt.Errorf("%w: 导入列表不能为空", ErrInvalidInput)
	}
	if len(items) > MaxBatchImportQuestions {
		return 0, fmt.Errorf("%w: 单次最多导入 %d 道题目", ErrInvalidInput, MaxBatchImportQuestions)
	}

	cleanItems := make([]model.ImportQuestionItem, 0, len(items))
	for i, raw := range items {
		norm, err := validateAndNormalizeQuestionFields(raw)
		if err != nil {
			return 0, fmt.Errorf("第 %d 题校验失败：%w", i+1, err)
		}
		cleanItems = append(cleanItems, norm)
	}
	return s.store.BatchImportQuestions(cleanItems, targetStatus)
}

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
		if optA == "" || optB == "" {
			return raw, errors.New("单选题至少须填写选项 A 与选项 B")
		}
		if len(ans) != 1 || !hasOptionContent(ans[0], optA, optB, optC, optD) {
			return raw, errors.New("单选题答案须为单个非空选项（A-D）")
		}
	case model.QuestionTypeMulti:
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
		// 判断题固定选项契约：A=正确，B=错误，C/D 置空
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

func normalizeOptionalQType(qType string) string {
	up := strings.ToUpper(strings.TrimSpace(qType))
	switch up {
	case model.QuestionTypeSingle, model.QuestionTypeMulti, model.QuestionTypeJudge:
		return up
	default:
		return ""
	}
}
