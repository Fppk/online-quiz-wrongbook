package handler

import (
	"fmt"
	"html/template"
	"log"
	"net/http"
	"path/filepath"

	"online-quiz-wrongbook/internal/model"
)

// ============================================================================
// M05（C10）：纯 GET 网页视图数据组装与 Go html/template 渲染引擎
// 严格对齐契约 5.2 节 ViewData 字段集合，所有动态文本经上下文转义防 XSS。
// ============================================================================

// ViewData 汇总 6 个业务页面模板渲染所需的全部公共及专有视图字段。
type ViewData struct {
	// --- 全站导航与消息提示公共字段 ---
	Title       string      // 页面 <title> 标题
	ActiveNav   string      // 导航栏高亮标记（index|practice|wrong|stats|auth|admin）
	CurrentUser *model.User // 当前已登录用户（公域游客态为 nil）
	Msg         string      // 顶部绿色成功反馈提示语
	ErrMsg      string      // 顶部红色错误提示语

	// --- 题库首页（index.html）与管理后台（admin.html）列表筛选字段 ---
	Subjects        []model.Subject  // 全量科目及其已上架题量概览
	Questions       []model.Question // 当前展示的题目列表
	FilterSubjectID int64            // 选中的科目过滤 ID（0 表示全部）
	FilterType      string           // 选中的题型过滤串（空串表示全部）

	// --- 逐题刷题页（practice.html）与 PRG 反馈字段 ---
	Mode         string                  // 刷题模式："all"（全部题库）或 "wrong"（个人错题）
	Question     *model.Question         // 当前展示题目指针（队列为空时 nil）
	NextQID      int64                   // 队列下一题编号（末题为 0）
	TotalCount   int                     // 当前队列总题数
	CurrentIndex int                     // 当前处于第几题（1-based）
	SubmitResult *model.SubmitResultView // 判分反馈卡片数据

	// --- 个人错题本（wrong_book.html）与学习统计（stats.html）字段 ---
	WrongItems     []model.WrongQuestionItem // 待巩固 ACTIVE 错题列表
	Stats          []model.SubjectStat       // 分科目答题与正确率统计列表
	HasAPIToken    bool                      // 用户是否已生成过个人 MCP 访问令牌
	GeneratedToken string                    // 重置后一次性展示的明文 MCP 令牌
}

// pageFiles 列出系统中所有需配合公共基础布局 layout.html 编译的子页面模板文件。
var pageFiles = []string{
	"index.html",
	"practice.html",
	"wrong_book.html",
	"stats.html",
	"auth.html",
	"admin.html",
}

// LoadTemplates 在服务启动时预解析布局模板与全部页面子模板，避免每次请求重复磁盘 IO。
func LoadTemplates(dir string) (map[string]*template.Template, error) {
	layoutPath := filepath.Join(dir, "layout.html")
	tplMap := make(map[string]*template.Template, len(pageFiles))

	for _, name := range pageFiles {
		pagePath := filepath.Join(dir, name)
		parsed, err := template.ParseFiles(layoutPath, pagePath)
		if err != nil {
			return nil, fmt.Errorf("解析模板 %s 失败: %w", name, err)
		}
		tplMap[name] = parsed
	}
	return tplMap, nil
}

// renderPage 执行预解析的 html/template 并向响应写入标准 UTF-8 HTML 文档。
func (h *Handler) renderPage(w http.ResponseWriter, name string, data ViewData) {
	tpl, ok := h.templates[name]
	if !ok {
		http.Error(w, "页面模板不存在", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tpl.ExecuteTemplate(w, "layout", data); err != nil {
		log.Printf("模板渲染错误 (%s): %v", name, err)
		http.Error(w, "页面渲染失败", http.StatusInternalServerError)
	}
}

// newBaseViewData 构建携带登录身份与 URL 消息提示的基础 ViewData。
func (h *Handler) newBaseViewData(r *http.Request, title, activeNav string) ViewData {
	return ViewData{
		Title:       title,
		ActiveNav:   activeNav,
		CurrentUser: h.currentUser(r),
		Msg:         r.URL.Query().Get("msg"),
		ErrMsg:      r.URL.Query().Get("err"),
	}
}

// pageHome 渲染公开题库首页目录（GET /{$}），免登录可访问。
func (h *Handler) pageHome(w http.ResponseWriter, r *http.Request) {
	// 解析可选的科目与题型筛选参数，缺省均返回全量已上架题目
	subID := parseInt64(r.URL.Query().Get("subject_id"))
	qType := r.URL.Query().Get("q_type")

	// 查询全量科目（含各科当前 PUBLISHED 题量）用于首页筛选框与概览卡片
	subjects, err := h.quizSvc.ListSubjects()
	if err != nil {
		http.Error(w, "加载科目失败", http.StatusInternalServerError)
		return
	}
	// 仅读取已上架（PUBLISHED）题库，严禁展示 ARCHIVED 草稿或已下架题目
	questions, err := h.quizSvc.ListPublicQuestions(subID, qType)
	if err != nil {
		http.Error(w, "加载题库失败", http.StatusInternalServerError)
		return
	}

	// 组装首页 ViewData 并保持导航栏 "index" 高亮
	data := h.newBaseViewData(r, "公开题库目录", "index")
	data.Subjects = subjects
	data.Questions = questions
	data.FilterSubjectID = subID
	data.FilterType = qType
	h.renderPage(w, "index.html", data)
}

// pagePractice 渲染逐题刷题页并承接 303 PRG 重定向后的判分反馈（GET /practice）。
func (h *Handler) pagePractice(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mode := q.Get("mode")
	user := h.currentUser(r)

	// 若未登录却尝试进入个人错题重刷队列（mode=wrong），303 跳转至登录页
	if mode == "wrong" && user == nil {
		http.Redirect(w, r, "/login?err=请登录后再进入个人错题重刷", http.StatusSeeOther)
		return
	}

	var userID int64
	if user != nil {
		userID = user.ID
	}

	// 读取队列过滤条件、当前题号及 PRG 重定向带回的判分反馈参数
	subID := parseInt64(q.Get("subject_id"))
	qType := q.Get("q_type")
	qid := parseInt64(q.Get("qid"))
	recordID := parseInt64(q.Get("record_id"))
	guestAns := q.Get("guest_ans")
	guestOK := q.Get("guest_ok")

	subjects, err := h.quizSvc.ListSubjects()
	if err != nil {
		http.Error(w, "加载科目失败", http.StatusInternalServerError)
		return
	}
	// 计算当前题目指针、下一题游标（NextQID）以及对应的解析反馈视图
	state, err := h.quizSvc.GetPracticeState(userID, subID, qType, mode, qid, recordID, guestAns, guestOK)
	if err != nil {
		http.Error(w, "加载练习队列失败", http.StatusInternalServerError)
		return
	}

	data := h.newBaseViewData(r, "逐题刷题", "practice")
	data.Subjects = subjects
	data.FilterSubjectID = subID
	data.FilterType = qType
	data.Mode = state.Mode
	data.Question = state.Question
	data.NextQID = state.NextQID
	data.TotalCount = state.TotalCount
	data.CurrentIndex = state.CurrentIndex
	data.SubmitResult = state.SubmitResult
	h.renderPage(w, "practice.html", data)
}

// pageLogin 渲染统一登录与学习者公开注册界面（GET /login）。
func (h *Handler) pageLogin(w http.ResponseWriter, r *http.Request) {
	// 已登录用户访问登录页时直接重定向回首页
	if h.currentUser(r) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	data := h.newBaseViewData(r, "登录 / 注册", "auth")
	h.renderPage(w, "auth.html", data)
}

// pageWrongBook 渲染当前登录用户的待巩固错题本页面（GET /wrong-book）。
func (h *Handler) pageWrongBook(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login?err=请先登录后查看个人错题本", http.StatusSeeOther)
		return
	}
	// 查询视图 v_user_wrong_questions 获取本人全部 ACTIVE 待巩固错题
	items, err := h.quizSvc.ListWrongQuestions(user.ID)
	if err != nil {
		http.Error(w, "加载错题本失败", http.StatusInternalServerError)
		return
	}

	data := h.newBaseViewData(r, "个人错题本", "wrong")
	data.WrongItems = items
	h.renderPage(w, "wrong_book.html", data)
}

// pageStats 渲染个人分科目统计视图与 MCP 访问令牌配置界面（GET /stats）。
func (h *Handler) pageStats(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login?err=请先登录后查看学习统计", http.StatusSeeOther)
		return
	}
	// 常规 GET 访问不携带明文令牌，避免浏览器历史回退泄露密钥
	h.renderStatsWithToken(w, r, user, "", r.URL.Query().Get("msg"), r.URL.Query().Get("err"))
}

// renderStatsWithToken 共享用于 GET 统计页渲染与 POST 重置后一次性展示明文 MCP 令牌。
func (h *Handler) renderStatsWithToken(
	w http.ResponseWriter,
	r *http.Request,
	user *model.User,
	generatedToken, msg, errMsg string,
) {
	// 从数据库视图 v_subject_stats 查询当前用户各科练习统计
	stats, err := h.quizSvc.GetUserSubjectStats(user.ID)
	if err != nil {
		http.Error(w, "加载统计视图失败", http.StatusInternalServerError)
		return
	}
	data := ViewData{
		Title:          "学习统计与 MCP 接入",
		ActiveNav:      "stats",
		CurrentUser:    user,
		Msg:            msg,
		ErrMsg:         errMsg,
		Stats:          stats,
		HasAPIToken:    user.APITokenHash != "",
		GeneratedToken: generatedToken,
	}
	h.renderPage(w, "stats.html", data)
}

// pageAdmin 渲染系统管理员后台页面（GET /admin），拦截未登录或非 admin 角色请求。
func (h *Handler) pageAdmin(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login?err=请使用管理员账号登录", http.StatusSeeOther)
		return
	}
	// 严格验证管理员角色，普通学习者越权访问直接返回 HTTP 403 Forbidden
	if user.Role != model.RoleAdmin {
		http.Error(w, "权限不足：仅管理员可访问题库管理后台", http.StatusForbidden)
		return
	}

	// 读取可选科目过滤参数并展示全量（含下架与 AI 草稿）题目清单
	subID := parseInt64(r.URL.Query().Get("subject_id"))
	subjects, err := h.quizSvc.ListSubjects()
	if err != nil {
		http.Error(w, "加载科目失败", http.StatusInternalServerError)
		return
	}
	questions, err := h.quizSvc.ListAdminQuestions(subID)
	if err != nil {
		http.Error(w, "加载管理题目列表失败", http.StatusInternalServerError)
		return
	}

	data := h.newBaseViewData(r, "题库管理后台", "admin")
	data.Subjects = subjects
	data.Questions = questions
	data.FilterSubjectID = subID
	h.renderPage(w, "admin.html", data)
}
