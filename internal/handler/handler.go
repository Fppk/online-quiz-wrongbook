package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/model"
	"online-quiz-wrongbook/internal/service"
)

// ============================================================================
// M05（C09）：HTTP 路由总控、会话鉴权、PRG 写接口与只读公开脱敏 API
// 依赖 Go 1.22+ ServeMux 原生 HTTP 方法与路径参数匹配能力，零第三方 Web 框架。
// ============================================================================

const (
	// sessionCookieName 为前后端约定的安全会话 Cookie 名称。
	sessionCookieName = "quiz_session"
	// maxFormBodyBytes 限制普通表单 POST 请求最大包体为 64 KB，防范超大载荷攻击。
	maxFormBodyBytes = 64 << 10
	// maxImportBodyBytes 限制管理员 JSON 批量导题文件上传最大体积为 2 MB。
	maxImportBodyBytes = 2 << 20
)

// Handler 聚合认证服务、题库服务、MCP 端点与预解析 HTML 模板。
type Handler struct {
	authSvc   *service.AuthService
	quizSvc   *service.QuizService
	mcpSrv    http.Handler
	templates map[string]*template.Template
}

// NewHandler 装配全部核心依赖并生成 HTTP 路由处理器。
func NewHandler(
	authSvc *service.AuthService,
	quizSvc *service.QuizService,
	mcpSrv http.Handler,
	templates map[string]*template.Template,
) *Handler {
	return &Handler{
		authSvc:   authSvc,
		quizSvc:   quizSvc,
		mcpSrv:    mcpSrv,
		templates: templates,
	}
}

// Routes 注册全系统 18 条 HTTP 契约路由（覆盖浏览、PRG 刷题、认证、错题、管理与 MCP）。
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()

	// 1. 公域浏览与逐题刷题 PRG 链路（游客免登录可访问）
	mux.HandleFunc("GET /{$}", h.pageHome)
	mux.HandleFunc("GET /practice", h.pagePractice)
	mux.HandleFunc("POST /practice/submit", h.handlePracticeSubmit)

	// 2. 用户登录、公开注册与会话注销接口
	mux.HandleFunc("GET /login", h.pageLogin)
	mux.HandleFunc("POST /login", h.handleLogin)
	mux.HandleFunc("POST /register", h.handleRegister)
	mux.HandleFunc("POST /logout", h.handleLogout)

	// 3. 个人错题本、分科目正确率统计与个人 MCP 令牌签发
	mux.HandleFunc("GET /wrong-book", h.pageWrongBook)
	mux.HandleFunc("POST /wrong-book/{qid}/master", h.handleMarkMastered)
	mux.HandleFunc("GET /stats", h.pageStats)
	mux.HandleFunc("POST /stats/token", h.handleGenerateAPIToken)

	// 4. 标准 JSON-RPC 2.0 MCP 开放端口（供外部 AI 工具受控接入）
	mux.Handle("POST /mcp", h.mcpSrv)

	// 5. 管理员专属后台治理与批量导题路由
	mux.HandleFunc("GET /admin", h.pageAdmin)
	mux.HandleFunc("POST /admin/subjects", h.handleAdminCreateSubject)
	mux.HandleFunc("POST /admin/questions", h.handleAdminCreateQuestion)
	mux.HandleFunc("POST /admin/questions/{id}/status", h.handleAdminUpdateStatus)
	mux.HandleFunc("POST /admin/questions/import", h.handleAdminImportJSON)

	// 6. 公域只读 JSON 脱敏接口（严格剔除答案与解析字段）
	mux.HandleFunc("GET /api/questions", h.handlePublicQuestionsAPI)

	return mux
}

// currentUser 从 HttpOnly 会话 Cookie 解析当前登录用户；游客或失效会话返回 nil。
func (h *Handler) currentUser(r *http.Request) *model.User {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	return h.authSvc.GetUserFromSession(c.Value)
}

// handlePracticeSubmit 处理单题或错题提交：
// 1. 截断超 64 KB 恶意表单并验证目标题目为 PUBLISHED；
// 2. 登录用户持久化流水并返回 record_id；游客跳过写库仅携带临时判分参数；
// 3. 强制返回 303 See Other PRG 重定向，彻底杜绝 F5 刷新导致的重复计分。
func (h *Handler) handlePracticeSubmit(w http.ResponseWriter, r *http.Request) {
	// 验证 HTTP 表单包体大小并解析表单字段
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/practice", "", "请求体积超限或表单格式无效")
		return
	}

	// 读取隐藏上下文参数，确保重定向后仍停留在同一筛选队列与题号
	qid := parseInt64(r.FormValue("question_id"))
	subID := r.FormValue("subject_id")
	qType := r.FormValue("q_type")
	mode := r.FormValue("mode")
	// 注意：多选题使用同名复选框 answer，必须调用切片 r.Form["answer"] 全部收集
	rawAnswers := r.Form["answer"]

	baseTarget := buildPracticeURL(subID, qType, mode, qid)
	var userID int64
	if user := h.currentUser(r); user != nil {
		userID = user.ID
	}

	// 调用业务服务执行状态校验、策略判分与条件流水写库
	recordID, normAns, isCorrect, _, err := h.quizSvc.SubmitAnswer(userID, qid, rawAnswers)
	if err != nil {
		redirectWithMessage(w, r, baseTarget, "", err.Error())
		return
	}

	u, _ := url.Parse(baseTarget)
	qp := u.Query()
	if userID > 0 {
		// 登录用户仅回传记录 ID，结果详情由 GET /practice 按本人归属安全反查
		qp.Set("record_id", strconv.FormatInt(recordID, 10))
	} else {
		// 游客不落库，通过 URL 查询参数在单次 PRG 跳转中临时展示本次答案对错与解析
		qp.Set("guest_ans", normAns)
		if isCorrect {
			qp.Set("guest_ok", "1")
		} else {
			qp.Set("guest_ok", "0")
		}
	}
	u.RawQuery = qp.Encode()
	// 严格返回 HTTP 303 See Other 强制浏览器切换为幂等 GET 请求
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// handleLogin 校验用户名密码成功后写入 HttpOnly + SameSite=Lax 会话 Cookie。
func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/login", "", "表单请求格式无效或超出大小限制")
		return
	}
	username := r.FormValue("username")
	password := r.FormValue("password")

	token, _, err := h.authSvc.Login(username, password)
	if err != nil {
		redirectWithMessage(w, r, "/login", "", err.Error())
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   86400,
		HttpOnly: true,                 // 阻断 XSS 脚本读取 document.cookie
		SameSite: http.SameSiteLaxMode, // 兼顾同站导航体验与基础跨站写请求防护
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleRegister 接收公开注册提交并固定赋予普通学习者（student）角色。
func (h *Handler) handleRegister(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/login", "", "表单请求格式无效或超出大小限制")
		return
	}
	username := r.FormValue("username")
	password := r.FormValue("password")

	if _, err := h.authSvc.RegisterStudent(username, password); err != nil {
		redirectWithMessage(w, r, "/login", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/login", "注册成功，请登录开始刷题并追踪个人错题", "")
}

// handleLogout 销毁服务端内存 Session 并主动过期客户端 Cookie。
func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		h.authSvc.Logout(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleMarkMastered 允许已登录用户手动核销本人错题本中的 ACTIVE 记录。
func (h *Handler) handleMarkMastered(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login?err=请先登录", http.StatusSeeOther)
		return
	}
	qid := parseInt64(r.PathValue("qid"))
	if qid <= 0 {
		redirectWithMessage(w, r, "/wrong-book", "", "无效的题目编号")
		return
	}
	if err := h.quizSvc.MarkWrongMastered(user.ID, qid); err != nil {
		redirectWithMessage(w, r, "/wrong-book", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/wrong-book", "已将该错题标记为已掌握", "")
}

// handleGenerateAPIToken 生成当前用户的 32B 随机 MCP 令牌，并将明文直接带回 stats.html 展示一次。
func (h *Handler) handleGenerateAPIToken(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login?err=请先登录", http.StatusSeeOther)
		return
	}
	rawToken, err := h.authSvc.GenerateAPIToken(user.ID)
	if err != nil {
		redirectWithMessage(w, r, "/stats", "", "生成访问令牌失败")
		return
	}
	// 明文令牌绝不写入 URL 参数或持久化存储，仅随本次 HTML 响应渲染一次
	h.renderStatsWithToken(w, r, user, rawToken, "已成功重置个人 MCP 访问令牌，请立即妥善复制（仅展示一次）", "")
}

// requireAdmin 管理员写操作统一前置守卫：未登录跳登录页，非管理员返回 403 Forbidden。
func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) (*model.User, bool) {
	user := h.currentUser(r)
	if user == nil {
		http.Redirect(w, r, "/login?err=请先登录管理员账号", http.StatusSeeOther)
		return nil, false
	}
	if user.Role != model.RoleAdmin {
		http.Error(w, "权限不足：需要管理员权限", http.StatusForbidden)
		return nil, false
	}
	return user, true
}

// handleAdminCreateSubject 处理管理员新建科目请求，重名错误原样带回管理页提示。
func (h *Handler) handleAdminCreateSubject(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/admin", "", "请求体积超限或格式无效")
		return
	}
	if _, err := h.quizSvc.CreateSubject(r.FormValue("name"), r.FormValue("description")); err != nil {
		redirectWithMessage(w, r, "/admin", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/admin", "已新增科目", "")
}

// handleAdminCreateQuestion 校验管理员录入的单道题目并上架发布。
func (h *Handler) handleAdminCreateQuestion(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/admin", "", "请求体积超限或格式无效")
		return
	}
	// 严格对照契约表单字段名组装 Question 领域对象
	q := model.Question{
		SubjectID:     parseInt64(r.FormValue("subject_id")),
		QType:         r.FormValue("q_type"),
		Stem:          r.FormValue("stem"),
		OptionA:       r.FormValue("option_a"),
		OptionB:       r.FormValue("option_b"),
		OptionC:       r.FormValue("option_c"),
		OptionD:       r.FormValue("option_d"),
		CorrectAnswer: r.FormValue("correct_answer"),
		Explanation:   r.FormValue("explanation"),
		Status:        model.QuestionStatusPublished,
	}
	if _, err := h.quizSvc.CreateQuestion(q); err != nil {
		redirectWithMessage(w, r, "/admin", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/admin", "新题目录入成功并已上架", "")
}

// handleAdminUpdateStatus 执行题目 PUBLISHED / ARCHIVED 软上下架切换（保护历史外键）。
func (h *Handler) handleAdminUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/admin", "", "表单请求格式无效")
		return
	}
	id := parseInt64(r.PathValue("id"))
	status := r.FormValue("status")
	if err := h.quizSvc.UpdateQuestionStatus(id, status); err != nil {
		redirectWithMessage(w, r, "/admin", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/admin", fmt.Sprintf("题目 #%d 状态已更新为 %s", id, strings.ToUpper(status)), "")
}

// handleAdminImportJSON 接收 ≤2 MB 的 JSON 文件并触发全量预校验 + 单事务导题。
func (h *Handler) handleAdminImportJSON(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	// 硬性限定请求包体最大 2 MB，防止超大上传耗尽服务内存
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBodyBytes)
	if err := r.ParseMultipartForm(maxImportBodyBytes); err != nil {
		redirectWithMessage(w, r, "/admin", "", "导入文件不能超过 2 MB")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		redirectWithMessage(w, r, "/admin", "", "请先选择待导入的 .json 文件")
		return
	}
	defer file.Close()

	// 多读 1 字节以检测超限边界，防止构造畸形 Multipart 绕过解析上限
	rawBytes, err := io.ReadAll(io.LimitReader(file, maxImportBodyBytes+1))
	if err != nil {
		redirectWithMessage(w, r, "/admin", "", "读取导入文件失败")
		return
	}
	if len(rawBytes) > maxImportBodyBytes {
		redirectWithMessage(w, r, "/admin", "", "JSON 文件体积超过 2 MB 上限")
		return
	}

	var items []model.ImportQuestionItem
	if err := json.Unmarshal(rawBytes, &items); err != nil {
		redirectWithMessage(w, r, "/admin", "", "JSON 格式解析失败，请核对题单数组格式")
		return
	}

	// 管理员人工导入题单经校验后直接发布为 PUBLISHED 状态
	count, err := h.quizSvc.ValidateAndImportQuestions(items, model.QuestionStatusPublished)
	if err != nil {
		redirectWithMessage(w, r, "/admin", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/admin", fmt.Sprintf("批量校验通过，成功事务导入 %d 道题目", count), "")
}

// handlePublicQuestionsAPI 提供无登录公开只读接口，仅输出脱敏 PublicQuestionDTO。
func (h *Handler) handlePublicQuestionsAPI(w http.ResponseWriter, r *http.Request) {
	subID := parseInt64(r.URL.Query().Get("subject_id"))
	qType := r.URL.Query().Get("q_type")

	dtos, err := h.quizSvc.ListPublicQuestionsDTO(subID, qType)
	if err != nil {
		if errors.Is(err, dao.ErrNotFound) {
			http.Error(w, "[]", http.StatusOK)
			return
		}
		http.Error(w, `{"error":"查询题库失败"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(dtos)
}

// buildPracticeURL 拼装保留科目、题型与刷题模式的重定向基准地址。
func buildPracticeURL(subID, qType, mode string, qid int64) string {
	v := url.Values{}
	if subID != "" && subID != "0" {
		v.Set("subject_id", subID)
	}
	if qType != "" {
		v.Set("q_type", qType)
	}
	if mode != "" {
		v.Set("mode", mode)
	}
	if qid > 0 {
		v.Set("qid", strconv.FormatInt(qid, 10))
	}
	if len(v) == 0 {
		return "/practice"
	}
	return "/practice?" + v.Encode()
}

// redirectWithMessage 执行统一 303 See Other 重定向并安全编码 URL 提示信息。
func redirectWithMessage(w http.ResponseWriter, r *http.Request, target, msg, errMsg string) {
	u, err := url.Parse(target)
	if err != nil {
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	q := u.Query()
	if msg != "" {
		q.Set("msg", msg)
	}
	if errMsg != "" {
		q.Set("err", errMsg)
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// parseInt64 安全解析非负整数参数，格式非法或负数时统一降级为 0。
func parseInt64(s string) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}
