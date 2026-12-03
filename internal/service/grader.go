package service

import (
	"fmt"
	"sort"
	"strings"

	"online-quiz-wrongbook/internal/model"
)

// Grader 定义客观题判分策略接口（Strategy Pattern），按题型统一解耦判分逻辑。
type Grader interface {
	Type() string
	Grade(correctAnswer, userAnswer string) bool
}

// NormalizeAnswer 对用户输入或预置标准答案执行规范化：
// 去除空白并转大写，仅保留有效选项字符 A-D 后去重按升序拼接（如 "c, a a" -> "AC"）。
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

// JoinAndNormalizeAnswers 将多选表单提交的多个同名值合并后统一规范化。
func JoinAndNormalizeAnswers(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	return NormalizeAnswer(strings.Join(parts, ""))
}

// SingleChoiceGrader 实现单选题（SINGLE）判分策略：仅接受唯一单个选项匹配。
type SingleChoiceGrader struct{}

// Type 返回单选题型标识。
func (SingleChoiceGrader) Type() string { return model.QuestionTypeSingle }

// Grade 判定单选题标准化答案是否完全相等。
func (SingleChoiceGrader) Grade(correctAnswer, userAnswer string) bool {
	ca := NormalizeAnswer(correctAnswer)
	ua := NormalizeAnswer(userAnswer)
	return len(ca) == 1 && ca == ua
}

// MultiChoiceGrader 实现多选题（MULTI）判分策略：支持乱序勾选并在全选一致时判对。
type MultiChoiceGrader struct{}

// Type 返回多选题型标识。
func (MultiChoiceGrader) Type() string { return model.QuestionTypeMulti }

// Grade 对多选题选项去重排序后进行集合精确匹配。
func (MultiChoiceGrader) Grade(correctAnswer, userAnswer string) bool {
	ca := sortUniqueLetters(NormalizeAnswer(correctAnswer))
	ua := sortUniqueLetters(NormalizeAnswer(userAnswer))
	return len(ca) >= 2 && ca == ua
}

// JudgeGrader 实现判断题（JUDGE）判分策略：仅接受 A（正确）或 B（错误）。
type JudgeGrader struct{}

// Type 返回判断题型标识。
func (JudgeGrader) Type() string { return model.QuestionTypeJudge }

// Grade 校验判断题单选结果是否命中 A 或 B。
func (JudgeGrader) Grade(correctAnswer, userAnswer string) bool {
	ca := NormalizeAnswer(correctAnswer)
	ua := NormalizeAnswer(userAnswer)
	return (ca == "A" || ca == "B") && ca == ua
}

var graderRegistry = map[string]Grader{
	model.QuestionTypeSingle: SingleChoiceGrader{},
	model.QuestionTypeMulti:  MultiChoiceGrader{},
	model.QuestionTypeJudge:  JudgeGrader{},
}

// GraderFor 根据题型常量从策略注册表获取对应判分器。
func GraderFor(qType string) (Grader, error) {
	g, ok := graderRegistry[strings.ToUpper(strings.TrimSpace(qType))]
	if !ok {
		return nil, fmt.Errorf("不支持的题型: %s", qType)
	}
	return g, nil
}

func sortUniqueLetters(s string) string {
	if len(s) <= 1 {
		return s
	}
	chars := []byte(s)
	sort.Slice(chars, func(i, j int) bool { return chars[i] < chars[j] })
	return string(chars)
}
