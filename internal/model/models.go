package model

// 用户角色常量，对应数据库 users.role 的 CHECK 约束。
const (
	RoleStudent = "student" // 普通注册学习者
	RoleAdmin   = "admin"   // 系统管理员
)

// 题型常量，对应数据库 questions.q_type 的 CHECK 约束。
const (
	QuestionTypeSingle = "SINGLE" // 单选题
	QuestionTypeMulti  = "MULTI"  // 多选题
	QuestionTypeJudge  = "JUDGE"  // 判断题
)

// 题目上架状态常量，禁止物理删除题目以保护历史流水。
const (
	QuestionStatusPublished = "PUBLISHED" // 已上架（允许公域浏览与作答）
	QuestionStatusArchived  = "ARCHIVED"  // 已下架/草稿（禁止新提交作答）
)

// 个人错题本状态常量，由数据库对称触发器或用户手动消错维护。
const (
	WrongStatusActive   = "ACTIVE"   // 待巩固错题
	WrongStatusMastered = "MASTERED" // 已掌握错题
)

// RunMode 表示应用运行模式，用于区分开发种子环境与发布持久化环境。
const (
	RunModeDev     = "dev"     // 开发模式：每次启动重建 dev.db 并灌入测试种子
	RunModeRelease = "release" // 发布模式：持久化 release.db 并执行非阻塞冷启动
)

// User 表示系统注册用户实体（含个人 MCP 访问令牌哈希）。
type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"` // 加盐 SHA-256 摘要，禁止序列化输出
	Role         string `json:"role"`
	APITokenHash string `json:"-"` // 个人 MCP Bearer 令牌的 SHA-256 摘要
	CreatedAt    string `json:"created_at"`
}

// Subject 表示题库所属学科科目。
type Subject struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	PublishedCount int    `json:"published_count"` // 统计字段：当前已上架题目数量
	CreatedAt      string `json:"created_at"`
}

// Question 表示数据库中的完整题目实体（含原子选项列与答案解析）。
type Question struct {
	ID            int64  `json:"id"`
	SubjectID     int64  `json:"subject_id"`
	SubjectName   string `json:"subject_name"`
	QType         string `json:"q_type"`
	Stem          string `json:"stem"`
	OptionA       string `json:"option_a"`
	OptionB       string `json:"option_b"`
	OptionC       string `json:"option_c"`
	OptionD       string `json:"option_d"`
	CorrectAnswer string `json:"correct_answer"`
	Explanation   string `json:"explanation"`
	Status        string `json:"status"`
	CreatedAt     string `json:"created_at"`
}

// PublicQuestionDTO 是公开只读 JSON 接口返回的脱敏题目模型。
// 严格剔除 correct_answer 与 explanation，防止爬虫一次性抓取公域答案。
type PublicQuestionDTO struct {
	ID          int64  `json:"id"`
	SubjectID   int64  `json:"subject_id"`
	SubjectName string `json:"subject_name"`
	QType       string `json:"q_type"`
	Stem        string `json:"stem"`
	OptionA     string `json:"option_a"`
	OptionB     string `json:"option_b"`
	OptionC     string `json:"option_c"`
	OptionD     string `json:"option_d"`
}

// ToPublicDTO 将内部完整题目模型转换为对外只读脱敏 DTO。
func (q Question) ToPublicDTO() PublicQuestionDTO {
	return PublicQuestionDTO{
		ID:          q.ID,
		SubjectID:   q.SubjectID,
		SubjectName: q.SubjectName,
		QType:       q.QType,
		Stem:        q.Stem,
		OptionA:     q.OptionA,
		OptionB:     q.OptionB,
		OptionC:     q.OptionC,
		OptionD:     q.OptionD,
	}
}

// AnswerRecord 表示已登录学习者的一次正式刷题流水记录。
type AnswerRecord struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	QuestionID int64  `json:"question_id"`
	UserAnswer string `json:"user_answer"`
	IsCorrect  bool   `json:"is_correct"`
	AnsweredAt string `json:"answered_at"`
}

// WrongQuestionItem 对应数据库视图 v_user_wrong_questions 的一行记录。
type WrongQuestionItem struct {
	WrongID        int64  `json:"wrong_id"`
	UserID         int64  `json:"user_id"`
	WrongCount     int    `json:"wrong_count"`
	WrongStatus    string `json:"wrong_status"`
	UpdatedAt      string `json:"updated_at"`
	QuestionID     int64  `json:"question_id"`
	SubjectName    string `json:"subject_name"`
	QType          string `json:"q_type"`
	Stem           string `json:"stem"`
	OptionA        string `json:"option_a"`
	OptionB        string `json:"option_b"`
	OptionC        string `json:"option_c"`
	OptionD        string `json:"option_d"`
	CorrectAnswer  string `json:"correct_answer"`
	Explanation    string `json:"explanation"`
	QuestionStatus string `json:"question_status"`
}

// SubjectStat 对应数据库视图 v_subject_stats 的分科目正确率聚合统计项。
type SubjectStat struct {
	UserID        int64   `json:"user_id"`
	SubjectID     int64   `json:"subject_id"`
	SubjectName   string  `json:"subject_name"`
	TotalAttempts int     `json:"total_attempts"`
	CorrectCount  int     `json:"correct_count"`
	AccuracyPct   float64 `json:"accuracy_pct"`
}

// ImportQuestionItem 表示管理员或 MCP 草稿接口传入的单道待导入题目结构。
type ImportQuestionItem struct {
	Subject       string `json:"subject"`
	QType         string `json:"q_type"`
	Stem          string `json:"stem"`
	OptionA       string `json:"option_a"`
	OptionB       string `json:"option_b"`
	OptionC       string `json:"option_c"`
	OptionD       string `json:"option_d"`
	CorrectAnswer string `json:"correct_answer"`
	Explanation   string `json:"explanation"`
}

// SubmitResultView 封装 PRG 重定向后在刷题页展示的判分反馈与解析视图数据。
type SubmitResultView struct {
	UserAnswer    string
	IsCorrect     bool
	CorrectAnswer string
	Explanation   string
	SavedToDB     bool
}
