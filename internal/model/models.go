package model

// ============================================================================
// M02（C02）：领域实体、枚举常量与对外脱敏数据传输对象（DTO）定义
// 严格对齐系统契约总表，确保数据库枚举取值、业务层约束与表现层字段完全一致。
// ============================================================================

// 用户角色常量，对应数据库 users.role 的 CHECK 约束。
const (
	// RoleStudent 表示普通注册学习者，公开注册接口 /register 固定授予该角色。
	RoleStudent = "student"
	// RoleAdmin 表示系统管理员，严格通过 release 冷启动或开发种子初始化。
	RoleAdmin = "admin"
)

// 题型常量，对应数据库 questions.q_type 的 CHECK 约束。
const (
	// QuestionTypeSingle 表示纯文本单选题（仅允许单个 A-D 标准答案）。
	QuestionTypeSingle = "SINGLE"
	// QuestionTypeMulti 表示纯文本多选题（至少两个 A-D 选项，支持乱序判分）。
	QuestionTypeMulti = "MULTI"
	// QuestionTypeJudge 表示纯文本判断题（固定 option_a=正确、option_b=错误）。
	QuestionTypeJudge = "JUDGE"
)

// 题目上架状态常量，禁止物理删除题目以保护历史作答流水外键参照完整性。
const (
	// QuestionStatusPublished 表示已上架题目，公域首页、公开接口与逐题刷题均可访问。
	QuestionStatusPublished = "PUBLISHED"
	// QuestionStatusArchived 表示已下架题目或外部 AI 导入的待审草稿，禁止新提交作答。
	QuestionStatusArchived = "ARCHIVED"
)

// 个人错题本状态常量，由数据库对称触发器或用户手动消错自动维护。
const (
	// WrongStatusActive 表示待巩固错题，会在 v_user_wrong_questions 视图中展示。
	WrongStatusActive = "ACTIVE"
	// WrongStatusMastered 表示已掌握错题，不出现在待巩固错题队列但保留历史累计错次。
	WrongStatusMastered = "MASTERED"
)

// RunMode 表示应用运行模式，用于物理隔离开发测试库与正式持久化库。
const (
	// RunModeDev 为开发测试模式：每次启动清理并重建 data/dev.db，自动灌入测试种子。
	RunModeDev = "dev"
	// RunModeRelease 为发布持久化模式：保留 data/release.db 历史数据并执行无阻塞冷启动。
	RunModeRelease = "release"
)

// User 表示系统注册用户实体（含口令加盐摘要与个人 MCP 令牌哈希）。
type User struct {
	ID           int64  `json:"id"`         // 用户主键（自增 ID）
	Username     string `json:"username"`   // 唯一登录用户名（3~32 位字母/数字/下划线）
	PasswordHash string `json:"-"`          // 加盐 SHA-256 摘要（salt$hex），严禁 JSON 序列化输出
	Role         string `json:"role"`       // 用户角色（student / admin）
	APITokenHash string `json:"-"`          // 个人 MCP Bearer 令牌 SHA-256 摘要，库内不存明文
	CreatedAt    string `json:"created_at"` // 注册创建时间（本地时间字符串）
}

// Subject 表示题库所属学科科目分类实体。
type Subject struct {
	ID             int64  `json:"id"`              // 科目主键
	Name           string `json:"name"`            // 唯一科目名称（如“软件工程”）
	Description    string `json:"description"`     // 科目简要描述
	PublishedCount int    `json:"published_count"` // 派生统计字段：当前已上架（PUBLISHED）题量
	CreatedAt      string `json:"created_at"`      // 创建时间
}

// Question 表示数据库中的完整题目实体（严格遵循 1NF/3NF 原子选项列设计）。
type Question struct {
	ID            int64  `json:"id"`             // 题目主键
	SubjectID     int64  `json:"subject_id"`     // 所属科目外键
	SubjectName   string `json:"subject_name"`   // 联表查询得到的科目名称
	QType         string `json:"q_type"`         // 题型（SINGLE / MULTI / JUDGE）
	Stem          string `json:"stem"`           // 纯文本题干内容
	OptionA       string `json:"option_a"`       // 选项 A 文本（必填）
	OptionB       string `json:"option_b"`       // 选项 B 文本（必填）
	OptionC       string `json:"option_c"`       // 选项 C 文本（判断题置空）
	OptionD       string `json:"option_d"`       // 选项 D 文本（判断题置空）
	CorrectAnswer string `json:"correct_answer"` // 经 NormalizeAnswer 规范化后的标准答案串
	Explanation   string `json:"explanation"`    // 标准解析说明
	Status        string `json:"status"`         // 上下架状态（PUBLISHED / ARCHIVED）
	CreatedAt     string `json:"created_at"`     // 录入时间
}

// PublicQuestionDTO 是公开只读 JSON 接口 /api/questions 返回的脱敏题目模型。
// 设计目标：严格剔除 correct_answer 与 explanation 字段，防止爬虫一次性抓取公域答案。
type PublicQuestionDTO struct {
	ID          int64  `json:"id"`           // 题目编号
	SubjectID   int64  `json:"subject_id"`   // 所属科目编号
	SubjectName string `json:"subject_name"` // 所属科目名称
	QType       string `json:"q_type"`       // 题型枚举
	Stem        string `json:"stem"`         // 题干文本
	OptionA     string `json:"option_a"`     // 选项 A
	OptionB     string `json:"option_b"`     // 选项 B
	OptionC     string `json:"option_c"`     // 选项 C
	OptionD     string `json:"option_d"`     // 选项 D
}

// ToPublicDTO 将内部完整题目实体投影为对外安全脱敏的 PublicQuestionDTO。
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
// 每次插入该表时，SQLite 对称触发器会自动联动更新 wrong_book。
type AnswerRecord struct {
	ID         int64  `json:"id"`          // 流水主键（PRG 重定向携带的 record_id）
	UserID     int64  `json:"user_id"`     // 作答用户外键
	QuestionID int64  `json:"question_id"` // 题目外键
	UserAnswer string `json:"user_answer"` // 规范化后的用户作答串
	IsCorrect  bool   `json:"is_correct"`  // 判分结果（true=答对，false=答错）
	AnsweredAt string `json:"answered_at"` // 提交时间戳
}

// WrongQuestionItem 对应数据库视图 v_user_wrong_questions 的单条待巩固错题记录。
type WrongQuestionItem struct {
	WrongID        int64  `json:"wrong_id"`        // 错题本主键
	UserID         int64  `json:"user_id"`         // 所属学习者 ID
	WrongCount     int    `json:"wrong_count"`     // 历史累计错误次数
	WrongStatus    string `json:"wrong_status"`    // 错题状态（视图过滤后恒为 ACTIVE）
	UpdatedAt      string `json:"updated_at"`      // 最近一次出错或状态变更时间
	QuestionID     int64  `json:"question_id"`     // 题目编号
	SubjectName    string `json:"subject_name"`    // 所属科目名称
	QType          string `json:"q_type"`          // 题型枚举
	Stem           string `json:"stem"`            // 题干内容
	OptionA        string `json:"option_a"`        // 选项 A
	OptionB        string `json:"option_b"`        // 选项 B
	OptionC        string `json:"option_c"`        // 选项 C
	OptionD        string `json:"option_d"`        // 选项 D
	CorrectAnswer  string `json:"correct_answer"`  // 标准答案（错题回顾页面展示）
	Explanation    string `json:"explanation"`     // 题目解析说明
	QuestionStatus string `json:"question_status"` // 原题状态（若为 ARCHIVED 则禁用重刷按钮）
}

// SubjectStat 对应数据库视图 v_subject_stats 的分科目正确率聚合统计项。
type SubjectStat struct {
	UserID        int64   `json:"user_id"`        // 所属学习者 ID
	SubjectID     int64   `json:"subject_id"`     // 科目编号
	SubjectName   string  `json:"subject_name"`   // 科目名称
	TotalAttempts int     `json:"total_attempts"` // 本科目累计正式作答次数
	CorrectCount  int     `json:"correct_count"`  // 本科目答对次数
	AccuracyPct   float64 `json:"accuracy_pct"`   // 保留 1 位小数的正确率百分比
}

// ImportQuestionItem 表示管理员文件批量导题与 MCP 草稿工具共用的单题结构。
type ImportQuestionItem struct {
	Subject       string `json:"subject"`        // 科目名称（不存在时事务内自动创建）
	QType         string `json:"q_type"`         // 题型（SINGLE / MULTI / JUDGE）
	Stem          string `json:"stem"`           // 题干
	OptionA       string `json:"option_a"`       // 选项 A
	OptionB       string `json:"option_b"`       // 选项 B
	OptionC       string `json:"option_c"`       // 选项 C
	OptionD       string `json:"option_d"`       // 选项 D
	CorrectAnswer string `json:"correct_answer"` // 标准答案
	Explanation   string `json:"explanation"`    // 解析说明
}

// SubmitResultView 封装 PRG 303 重定向后在刷题页底部展示的判分反馈卡片数据。
type SubmitResultView struct {
	UserAnswer    string // 本次规范化后的用户作答
	IsCorrect     bool   // 是否判对
	CorrectAnswer string // 标准答案
	Explanation   string // 题目解析
	SavedToDB     bool   // true=登录用户已落库；false=游客试做未入库
}
