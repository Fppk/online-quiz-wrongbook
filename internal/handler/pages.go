package handler

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"online-quiz-wrongbook/internal/model"
	"online-quiz-wrongbook/internal/service"
)

// ============================================================================
// M05（C10）：纯 GET 网页视图数据组装与缓冲 Go html/template 渲染引擎
// 严格对齐契约 ViewData 字段并补充现代交互界面所需状态，所有模板输出自动上下文转义。
// ============================================================================

// QueueNavItem 表示刷题页答题卡中的单个题号跳转项。
type QueueNavItem struct {
	Index   int   // 1-based 显示序号
	ID      int64 // 题目数据库主键
	Current bool  // 是否为当前正在作答的题目
}

// ViewData 汇总全站 7 个业务与错误页面模板渲染所需的全部公共及专有视图字段。
type ViewData struct {
	// --- 全站导航、权限与一次性提示公共字段 ---
	Title            string      // 页面 <title> 标题
	ActiveNav        string      // 导航栏高亮标记（index|practice|wrong|stats|auth|admin）
	CurrentUser      *model.User // 当前已登录用户（公域游客态为 nil）
	ActiveWrongCount int         // 导航栏红点角标：当前登录用户待巩固错题数
	DevMode          bool        // 是否处于开发演示模式（控制演示账号提示）
	RequestHost      string      // 当前 HTTP 访问主机（用于动态拼装 MCP 配置示例）
	Msg              string      // 顶部成功反馈提示语
	ErrMsg           string      // 顶部错误提示语

	// --- 题库首页（index.html）与管理后台（admin.html）列表筛选字段 ---
	Subjects            []model.Subject  // 全量科目及其已上架题量概览
	Questions           []model.Question // 当前展示的题目列表
	FilterSubjectID     int64            // 选中的科目过滤 ID（0 表示全部）
	FilterType          string           // 选中的题型过滤串（空串表示全部）
	FilterStatus        string           // 后台管理状态筛选（""|PUBLISHED|ARCHIVED）
	SearchQuery         string           // 题干或解析关键字搜索词
	TotalPublishedCount int              // 全站累计已上架题目数

	// --- 逐题刷题页（practice.html）与 PRG 反馈字段 ---
	Mode         string                  // 刷题模式："all"（全部题库）或 "wrong"（个人错题）
	Question     *model.Question         // 当前展示题目指针（队列为空时 nil）
	PrevQID      int64                   // 队列上一题编号（首题为 0）
	NextQID      int64                   // 队列下一题编号（末题为 0）
	QueueItems   []QueueNavItem          // 交互式答题卡跳转序列
	TotalCount   int                     // 当前队列总题数
	CurrentIndex int                     // 当前处于第几题（1-based）
	SubmitResult *model.SubmitResultView // 判分反馈卡片数据

	// --- 个人错题本（wrong_book.html）与学习统计（stats.html）字段 ---
	WrongItems         []model.WrongQuestionItem // 待巩固 ACTIVE 错题列表（可按科目/关键字筛选）
	FilterWrongSubject string                    // 错题本选中的科目过滤名称
	Stats              []model.SubjectStat       // 分科目答题与正确率统计列表
	StatsSummary       service.StatsSummary      // 综合刷题 KPI 汇总指标
	HasAPIToken        bool                      // 用户是否已生成过个人 MCP 访问令牌
	GeneratedToken     string                    // 重置后一次性展示的明文 MCP 令牌

	// --- 统一友好错误页（error.html）字段 ---
	ErrorCode   int    // HTTP 状态码（403/404/500）
	ErrorTitle  string // 错误标题
	ErrorDetail string // 友好恢复说明
}

// pageFiles 列出系统中所有需配合公共基础布局 layout.html 编译的子页面模板文件。
var pageFiles = []string{
	"index.html",
	"practice.html",
	"wrong_book.html",
	"stats.html",
	"auth.html",
	"admin.html",
	"error.html",
}

// templateFuncs 定义全站模板共用的中文语义映射与进度计算辅助函数（无内联脚本需要）。
var templateFuncs = template.FuncMap{
	"qTypeLabel": func(qt string) string {
		switch qt {
		case model.QuestionTypeSingle:
			return "单选题"
		case model.QuestionTypeMulti:
			return "多选题"
		case model.QuestionTypeJudge:
			return "判断题"
		default:
			return qt
		}
	},
	"roleLabel": func(role string) string {
		if role == model.RoleAdmin {
			return "管理员"
		}
		return "学习者"
	},
	"statusLabel": func(st string) string {
		if st == model.QuestionStatusPublished {
			return "已上架"
		}
		return "草稿 / 已下架"
	},
	"masteryClass": func(pct float64) string {
		switch {
		case pct >= 80:
			return "bar-high"
		case pct >= 60:
			return "bar-mid"
		default:
			return "bar-low"
		}
	},
	"percent": func(cur, total int) int {
		if total <= 0 {
			return 0
		}
		p := (cur * 100) / total
		if p < 0 {
			return 0
		}
		if p > 100 {
			return 100
		}
		return p
	},
	"add": func(a, b int) int { return a + b },
	"sub": func(a, b int) int { return a - b },
	"hasLetter": func(ans, letter string) bool {
		return ans != "" && letter != "" && strings.Contains(ans, letter)
	},
}

// LoadTemplates 在服务启动时从磁盘目录预解析布局模板与全部页面子模板。
func LoadTemplates(dir string) (map[string]*template.Template, error) {
	return LoadTemplatesFS(os.DirFS(dir))
}

// LoadTemplatesFS 从任意 fs.FS（支持 embed.FS 与 os.DirFS）预解析全部页面模板并绑定 FuncMap。
func LoadTemplatesFS(fsys fs.FS) (map[string]*template.Template, error) {
	tplMap := make(map[string]*template.Template, len(pageFiles))
	for _, name := range pageFiles {
		parsed, err := template.New("layout").Funcs(templateFuncs).ParseFS(fsys, "layout.html", name)
		if err != nil {
			return nil, fmt.Errorf("解析模板 %s 失败: %w", name, err)
		}
		tplMap[name] = parsed
	}
	return tplMap, nil
}

// renderPage 先将模板缓冲渲染至内存 bytes.Buffer 校验无误后，再统一写入状态码与完整 HTML 响应。
// 避免渲染中途出错导致向浏览器发送半截 HTML + 200 OK 状态。
func (h *Handler) renderPage(w http.ResponseWriter, r *http.Request, status int, name string, data ViewData) {
	tpl, ok := h.templates[name]
	if !ok {
		http.Error(w, "页面模板不存在", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		h.log().Error("template render failed",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("template", name),
			slog.String("err", err.Error()),
		)
		http.Error(w, "页面渲染失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// renderErrorPage 渲染带站点统一导航与视觉风格的友好错误提示页面（403 / 404 / 500）。
func (h *Handler) renderErrorPage(w http.ResponseWriter, r *http.Request, status int, title, detail string) {
	if _, hasErrTpl := h.templates["error.html"]; !hasErrTpl {
		http.Error(w, title+": "+detail, status)
		return
	}
	data := h.newBaseViewData(w, r, title, "")
	data.ErrorCode = status
	data.ErrorTitle = title
	data.ErrorDetail = detail
	h.renderPage(w, r, status, "error.html", data)
}

// newBaseViewData 构建携带登录身份、实时错题计数与一次性 Flash 消息的基础 ViewData。
func (h *Handler) newBaseViewData(w http.ResponseWriter, r *http.Request, title, activeNav string) ViewData {
	user := h.currentUser(r)
	wrongCount := 0
	if user != nil {
		if items, err := h.quizSvc.ListWrongQuestions(user.ID); err == nil {
			wrongCount = len(items)
		}
	}

	flashMsg, flashErr := consumeFlash(w, r)
	if qMsg := r.URL.Query().Get("msg"); qMsg != "" {
		flashMsg = qMsg
	}
	if qErr := r.URL.Query().Get("err"); qErr != "" {
		flashErr = qErr
	}

	host := r.Host
	if host == "" {
		host = "127.0.0.1:8080"
	}

	return ViewData{
		Title:            title,
		ActiveNav:        activeNav,
		CurrentUser:      user,
		ActiveWrongCount: wrongCount,
		DevMode:          h.devMode,
		RequestHost:      host,
		Msg:              flashMsg,
		ErrMsg:           flashErr,
	}
}

// pageHome 渲染公开题库首页目录（GET /{$}），免登录可访问，支持科目/题型/关键字筛选。
func (h *Handler) pageHome(w http.ResponseWriter, r *http.Request) {
	subID := parseInt64(r.URL.Query().Get("subject_id"))
	qType := r.URL.Query().Get("q_type")
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))

	subjects, err := h.quizSvc.ListSubjects()
	if err != nil {
		h.renderErrorPage(w, r, http.StatusInternalServerError, "加载失败", "暂时无法读取科目目录。")
		return
	}
	totalPublished := 0
	for _, s := range subjects {
		totalPublished += s.PublishedCount
	}

	questions, err := h.quizSvc.ListPublicQuestions(subID, qType)
	if err != nil {
		h.renderErrorPage(w, r, http.StatusInternalServerError, "加载失败", "暂时无法读取公开题库。")
		return
	}
	questions = service.FilterQuestionsByKeyword(questions, "", keyword)

	data := h.newBaseViewData(w, r, "公开题库目录", "index")
	data.Subjects = subjects
	data.Questions = questions
	data.FilterSubjectID = subID
	data.FilterType = strings.ToUpper(strings.TrimSpace(qType))
	data.SearchQuery = keyword
	data.TotalPublishedCount = totalPublished
	h.renderPage(w, r, http.StatusOK, "index.html", data)
}

// pagePractice 渲染逐题刷题页并承接 303 PRG 重定向后的判分反馈（GET /practice）。
func (h *Handler) pagePractice(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mode := q.Get("mode")
	user := h.currentUser(r)

	if mode == "wrong" && user == nil {
		redirectWithMessage(w, r, "/login", "", "请登录后再进入个人错题重刷")
		return
	}

	var userID int64
	if user != nil {
		userID = user.ID
	}

	subID := parseInt64(q.Get("subject_id"))
	qType := q.Get("q_type")
	qid := parseInt64(q.Get("qid"))
	recordID := parseInt64(q.Get("record_id"))
	guestAns := q.Get("guest_ans")
	guestOK := q.Get("guest_ok")

	subjects, err := h.quizSvc.ListSubjects()
	if err != nil {
		h.renderErrorPage(w, r, http.StatusInternalServerError, "加载失败", "暂时无法加载科目列表。")
		return
	}
	state, err := h.quizSvc.GetPracticeState(userID, subID, qType, mode, qid, recordID, guestAns, guestOK)
	if err != nil {
		h.renderErrorPage(w, r, http.StatusInternalServerError, "加载失败", "暂时无法构造当前刷题队列。")
		return
	}

	queueItems := make([]QueueNavItem, 0, len(state.QueueIDs))
	var currentID int64
	if state.Question != nil {
		currentID = state.Question.ID
	}
	for i, id := range state.QueueIDs {
		queueItems = append(queueItems, QueueNavItem{
			Index:   i + 1,
			ID:      id,
			Current: id == currentID,
		})
	}

	data := h.newBaseViewData(w, r, "逐题刷题", "practice")
	data.Subjects = subjects
	data.FilterSubjectID = subID
	data.FilterType = strings.ToUpper(strings.TrimSpace(qType))
	data.Mode = state.Mode
	data.Question = state.Question
	data.PrevQID = state.PrevQID
	data.NextQID = state.NextQID
	data.QueueItems = queueItems
	data.TotalCount = state.TotalCount
	data.CurrentIndex = state.CurrentIndex
	data.SubmitResult = state.SubmitResult
	h.renderPage(w, r, http.StatusOK, "practice.html", data)
}

// pageLogin 渲染统一登录与学习者公开注册界面（GET /login）。
func (h *Handler) pageLogin(w http.ResponseWriter, r *http.Request) {
	if h.currentUser(r) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	data := h.newBaseViewData(w, r, "登录 / 注册", "auth")
	h.renderPage(w, r, http.StatusOK, "auth.html", data)
}

// pageWrongBook 渲染当前登录用户的待巩固错题本页面（GET /wrong-book），支持按科目与关键字筛选。
func (h *Handler) pageWrongBook(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		redirectWithMessage(w, r, "/login", "", "请先登录后查看个人错题本")
		return
	}
	items, err := h.quizSvc.ListWrongQuestions(user.ID)
	if err != nil {
		h.renderErrorPage(w, r, http.StatusInternalServerError, "加载失败", "暂时无法加载个人错题本。")
		return
	}
	subjects, _ := h.quizSvc.ListSubjects()

	subFilter := strings.TrimSpace(r.URL.Query().Get("subject"))
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	filtered := service.FilterWrongItems(items, subFilter, keyword)

	data := h.newBaseViewData(w, r, "个人错题本", "wrong")
	data.Subjects = subjects
	data.WrongItems = filtered
	data.FilterWrongSubject = subFilter
	data.SearchQuery = keyword
	h.renderPage(w, r, http.StatusOK, "wrong_book.html", data)
}

// pageStats 渲染个人分科目统计视图与 MCP 访问令牌配置界面（GET /stats）。
func (h *Handler) pageStats(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		redirectWithMessage(w, r, "/login", "", "请先登录后查看学习统计")
		return
	}
	h.renderStatsWithToken(w, r, user, "", "", "")
}

// renderStatsWithToken 共享用于 GET 统计页渲染与 POST 重置后一次性展示明文 MCP 令牌。
func (h *Handler) renderStatsWithToken(
	w http.ResponseWriter,
	r *http.Request,
	user *model.User,
	generatedToken, msg, errMsg string,
) {
	stats, err := h.quizSvc.GetUserSubjectStats(user.ID)
	if err != nil {
		h.renderErrorPage(w, r, http.StatusInternalServerError, "加载失败", "暂时无法读取学习统计视图。")
		return
	}

	data := h.newBaseViewData(w, r, "学习统计与 MCP 接入", "stats")
	data.CurrentUser = user
	if msg != "" {
		data.Msg = msg
	}
	if errMsg != "" {
		data.ErrMsg = errMsg
	}
	data.Stats = stats
	data.StatsSummary = service.ComputeStatsSummary(stats, data.ActiveWrongCount)
	data.HasAPIToken = user.APITokenHash != "" || generatedToken != ""
	data.GeneratedToken = generatedToken
	h.renderPage(w, r, http.StatusOK, "stats.html", data)
}

// pageAdmin 渲染系统管理员后台页面（GET /admin），支持状态/科目/关键字过滤并拦截越权请求。
func (h *Handler) pageAdmin(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		redirectWithMessage(w, r, "/login", "", "请使用管理员账号登录")
		return
	}
	if user.Role != model.RoleAdmin {
		h.renderErrorPage(w, r, http.StatusForbidden, "权限不足 (403)", "仅管理员可访问题库管理后台。")
		return
	}

	subID := parseInt64(r.URL.Query().Get("subject_id"))
	statusFilter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	if statusFilter != model.QuestionStatusPublished && statusFilter != model.QuestionStatusArchived {
		statusFilter = ""
	}
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))

	subjects, err := h.quizSvc.ListSubjects()
	if err != nil {
		h.renderErrorPage(w, r, http.StatusInternalServerError, "加载失败", "暂时无法加载科目列表。")
		return
	}
	questions, err := h.quizSvc.ListAdminQuestions(subID)
	if err != nil {
		h.renderErrorPage(w, r, http.StatusInternalServerError, "加载失败", "暂时无法加载题库管理清单。")
		return
	}
	questions = service.FilterQuestionsByKeyword(questions, statusFilter, keyword)

	data := h.newBaseViewData(w, r, "题库管理后台", "admin")
	data.Subjects = subjects
	data.Questions = questions
	data.FilterSubjectID = subID
	data.FilterStatus = statusFilter
	data.SearchQuery = keyword
	h.renderPage(w, r, http.StatusOK, "admin.html", data)
}
