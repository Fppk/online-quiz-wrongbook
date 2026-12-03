package service

import (
	"fmt"
	"sort"
	"strings"

	"online-quiz-wrongbook/internal/model"
)

// ============================================================================
// M04（C06）：客观题判分策略模式与答案规范化部件
// 将单选、多选与判断三类题型的判分规则封装为可互换策略实现，符合开闭原则。
// ============================================================================

// Grader 定义客观题统一判分策略接口。
// 若未来扩展不定项选择等新题型，仅需新增接口实现并注册进 graderRegistry。
type Grader interface {
	// Type 返回当前策略对应的标准题型枚举标识。
	Type() string
	// Grade 对比标准答案与用户作答串并返回判分结果。
	Grade(correctAnswer, userAnswer string) bool
}

// NormalizeAnswer 对任意原始答案串实施统一规范化处理：
// 1. 去除首尾空白并转为大写；
// 2. 仅保留合法选项字符 'A'~'D'，忽略逗号、空格等冗余字符；
// 3. 使用定长布尔数组去重并按 A->D 升序输出（例如 "c, a b a" -> "ABC"），零堆分配额外开销。
func NormalizeAnswer(raw string) string {
	var seen [4]bool
	upper := strings.ToUpper(strings.TrimSpace(raw))
	for i := 0; i < len(upper); i++ {
		ch := upper[i]
		if ch >= 'A' && ch <= 'D' {
			seen[ch-'A'] = true
		}
	}

	var b strings.Builder
	b.Grow(4)
	for i, ok := range seen {
		if ok {
			b.WriteByte(byte('A' + i))
		}
	}
	return b.String()
}

// JoinAndNormalizeAnswers 将多选题复选框提交的多个同名表单参数合并并规范化。
func JoinAndNormalizeAnswers(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	return NormalizeAnswer(strings.Join(parts, ""))
}

// SingleChoiceGrader 实现单选题（SINGLE）判分策略：仅接受长度恰好为 1 的精准匹配。
type SingleChoiceGrader struct{}

// Type 返回单选题型标识 SINGLE。
func (SingleChoiceGrader) Type() string { return model.QuestionTypeSingle }

// Grade 判定单选题双方规范化单字符答案是否完全相同。
func (SingleChoiceGrader) Grade(correctAnswer, userAnswer string) bool {
	ca := NormalizeAnswer(correctAnswer)
	ua := NormalizeAnswer(userAnswer)
	return len(ca) == 1 && ca == ua
}

// MultiChoiceGrader 实现多选题（MULTI）判分策略：
// 忽略用户勾选顺序，所有正确选项全部命中且无漏选错选方判对。
type MultiChoiceGrader struct{}

// Type 返回多选题型标识 MULTI。
func (MultiChoiceGrader) Type() string { return model.QuestionTypeMulti }

// Grade 对多选题标准答案与用户作答分别升序去重后比对集合相等性。
func (MultiChoiceGrader) Grade(correctAnswer, userAnswer string) bool {
	ca := sortUniqueLetters(NormalizeAnswer(correctAnswer))
	ua := sortUniqueLetters(NormalizeAnswer(userAnswer))
	return len(ca) >= 2 && ca == ua
}

// JudgeGrader 实现判断题（JUDGE）判分策略：仅接受 A（正确）或 B（错误）。
type JudgeGrader struct{}

// Type 返回判断题型标识 JUDGE。
func (JudgeGrader) Type() string { return model.QuestionTypeJudge }

// Grade 判定判断题标准化结果是否匹配标准答案 A 或 B。
func (JudgeGrader) Grade(correctAnswer, userAnswer string) bool {
	ca := NormalizeAnswer(correctAnswer)
	ua := NormalizeAnswer(userAnswer)
	return (ca == "A" || ca == "B") && ca == ua
}

// graderRegistry 维护题型标识到策略实例的映射表，充当策略工厂数据源。
var graderRegistry = map[string]Grader{
	model.QuestionTypeSingle: SingleChoiceGrader{},
	model.QuestionTypeMulti:  MultiChoiceGrader{},
	model.QuestionTypeJudge:  JudgeGrader{},
}

// GraderFor 工厂方法：依据题型常量查找并返回对应的 Grader 策略实例。
func GraderFor(qType string) (Grader, error) {
	g, ok := graderRegistry[strings.ToUpper(strings.TrimSpace(qType))]
	if !ok {
		return nil, fmt.Errorf("不支持的题型: %s", qType)
	}
	return g, nil
}

// sortUniqueLetters 对已去重选项字母序列按 ASCII 字典序排列（防御性保障）。
func sortUniqueLetters(s string) string {
	if len(s) <= 1 {
		return s
	}
	chars := []byte(s)
	sort.Slice(chars, func(i, j int) bool { return chars[i] < chars[j] })
	return string(chars)
}
