package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"online-quiz-wrongbook/internal/model"
	"online-quiz-wrongbook/internal/service"
)

// ============================================================================
// M05（C09）：HTTP 路由总控、会话鉴权、PRG 写接口、Flash Cookie 与安全中间件装配
// 依赖 Go 1.25+ ServeMux + CrossOriginProtection + slog，零第三方 Web 框架。
// ============================================================================

const (
	// sessionCookieName 为前后端约定的安全会话 Cookie 名称。
	sessionCookieName = "quiz_session"
	// flashCookieName 存放一次性 PRG 操作提示（HttpOnly），保持重定向后 URL 清爽整洁。
	flashCookieName = "quiz_flash"
	// maxFormBodyBytes 限制普通表单 POST 请求最大包体为 64 KB，防范超大载荷攻击。
	maxFormBodyBytes = 64 << 10
	// maxImportBodyBytes 限制管理员 JSON 批量导题文件上传最大体积为 2 MB。
	maxImportBodyBytes = 2 << 20
)

// DBPinger 抽象数据库连接探活能力，供 /healthz 就绪检查使用。
type DBPinger interface {
	PingContext(ctx context.Context) error
}

// Option 定义 Handler 可选依赖配置函数（Functional Options Pattern）。
type Option func(*Handler)

// WithLogger 注入结构化日志记录器（默认输出至标准输出）。
func WithLogger(l *slog.Logger) Option {
	return func(h *Handler) {
		if l != nil {
			h.logger = l
		}
	}
}

// WithStaticFS 注入静态资源文件系统（支持 embed.FS 离线单文件运行）。
func WithStaticFS(fsys fs.FS) Option {
	return func(h *Handler) {
		h.staticFS = fsys
	}
}

// WithDevMode 标记当前是否处于开发演示模式（用于登录页展示演示账号快捷填充）。
func WithDevMode(dev bool) Option {
	return func(h *Handler) {
		h.devMode = dev
	}
}

// WithDBPinger 注入数据库探活接口供 /healthz 使用。
func WithDBPinger(p DBPinger) Option {
	return func(h *Handler) {
		h.dbPinger = p
	}
}

// Handler 聚合认证服务、题库服务、MCP 端点、静态资源与预解析 HTML 模板。
type Handler struct {
	authSvc   *service.AuthService
	quizSvc   *service.QuizService
	mcpSrv    http.Handler
	templates map[string]*template.Template
	logger    *slog.Logger
	staticFS  fs.FS
	devMode   bool
	dbPinger  DBPinger
}

// NewHandler 装配核心依赖及可选工程化配置并生成 HTTP 路由处理器。
func NewHandler(
	authSvc *service.AuthService,
	quizSvc *service.QuizService,
	mcpSrv http.Handler,
	templates map[string]*template.Template,
	opts ...Option,
) *Handler {
	h := &Handler{
		authSvc:   authSvc,
		quizSvc:   quizSvc,
		mcpSrv:    mcpSrv,
		templates: templates,
		logger:    slog.New(slog.NewTextHandler(os.Stdout, nil)),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

func (h *Handler) log() *slog.Logger {
	if h.logger != nil {
		return h.logger
	}
	return slog.Default()
}

// Routes 注册全系统 18 条契约路由及标准运维/REST/静态资源路由，并套用统一安全中间件链。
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

	// 4. 标准 MCP Streamable HTTP 端口（支持 POST 校验及标准 405 处理）
	mux.Handle("/mcp", h.mcpSrv)

	// 5. 管理员专属后台治理与批量导题路由
	mux.HandleFunc("GET /admin", h.pageAdmin)
	mux.HandleFunc("POST /admin/subjects", h.handleAdminCreateSubject)
	mux.HandleFunc("POST /admin/questions", h.handleAdminCreateQuestion)
	mux.HandleFunc("POST /admin/questions/{id}/status", h.handleAdminUpdateStatus)
	mux.HandleFunc("POST /admin/questions/import", h.handleAdminImportJSON)

	// 6. 公域只读 JSON 脱敏接口、标准化 v1 API、OpenAPI 与探活
	mux.HandleFunc("GET /api/questions", h.handlePublicQuestionsAPI)
	mux.HandleFunc("GET /api/v1/subjects", h.handleV1SubjectsAPI)
	mux.HandleFunc("GET /api/v1/questions", h.handleV1QuestionsAPI)
	mux.HandleFunc("GET /api/v1/questions/{id}", h.handleV1QuestionDetailAPI)
	mux.HandleFunc("GET /api/openapi.json", h.handleOpenAPI)
	mux.HandleFunc("GET /healthz", h.handleHealthz)

	// 7. 内嵌静态 CSS / JS 资源服务与统一 404 兜底页
	mux.HandleFunc("GET /static/{path...}", h.handleStaticAsset)
	mux.HandleFunc("/", h.handleNotFound)

	return h.chainMiddlewares(mux)
}

// handleStaticAsset 从 staticFS 安全提供样式与交互脚本（支持强缓存与防目录穿越）。
func (h *Handler) handleStaticAsset(w http.ResponseWriter, r *http.Request) {
	if h.staticFS == nil {
		h.renderErrorPage(w, r, http.StatusNotFound, "资源不存在 (404)", "请求的静态资源未配置。")
		return
	}
	assetName := strings.TrimPrefix(r.PathValue("path"), "/")
	if assetName == "" || strings.Contains(assetName, "..") || strings.Contains(assetName, "/") {
		h.renderErrorPage(w, r, http.StatusNotFound, "资源不存在 (404)", "请求的静态文件不存在。")
		return
	}
	data, err := fs.ReadFile(h.staticFS, assetName)
	if err != nil {
		h.renderErrorPage(w, r, http.StatusNotFound, "资源不存在 (404)", "请求的静态文件不存在。")
		return
	}
	switch {
	case strings.HasSuffix(assetName, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(assetName, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// handleNotFound 统一渲染 404 错误页或 RFC 9457 JSON 问题详情。
func (h *Handler) handleNotFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeProblem(w, r, http.StatusNotFound, "endpoint-not-found", "请求的 API 路径不存在")
		return
	}
	h.renderErrorPage(w, r, http.StatusNotFound, "页面不存在 (404)", "你访问的页面地址不存在或已被移动。")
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
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/practice", "", "请求体积超限或表单格式无效")
		return
	}

	qid := parseInt64(r.FormValue("question_id"))
	subID := r.FormValue("subject_id")
	qType := r.FormValue("q_type")
	mode := r.FormValue("mode")
	rawAnswers := r.Form["answer"]

	baseTarget := buildPracticeURL(subID, qType, mode, qid)
	var userID int64
	if user := h.currentUser(r); user != nil {
		userID = user.ID
	}

	recordID, normAns, isCorrect, _, err := h.quizSvc.SubmitAnswer(userID, qid, rawAnswers)
	if err != nil {
		redirectWithMessage(w, r, baseTarget, "", err.Error())
		return
	}

	u, _ := url.Parse(baseTarget)
	qp := u.Query()
	if userID > 0 {
		qp.Set("record_id", strconv.FormatInt(recordID, 10))
	} else {
		qp.Set("guest_ans", normAns)
		if isCorrect {
			qp.Set("guest_ok", "1")
		} else {
			qp.Set("guest_ok", "0")
		}
	}
	u.RawQuery = qp.Encode()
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

	token, user, err := h.authSvc.Login(username, password)
	if err != nil {
		redirectWithMessage(w, r, "/login", "", err.Error())
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   86400,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	redirectWithMessage(w, r, "/", fmt.Sprintf("欢迎回来，%s！", user.Username), "")
}

// handleRegister 接收公开注册提交并固定赋予普通学习者（student）角色。
func (h *Handler) handleRegister(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/login#register", "", "表单请求格式无效或超出大小限制")
		return
	}
	username := r.FormValue("username")
	password := r.FormValue("password")

	if _, err := h.authSvc.RegisterStudent(username, password); err != nil {
		redirectWithMessage(w, r, "/login#register", "", err.Error())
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
	redirectWithMessage(w, r, "/", "已安全退出登录", "")
}

// handleMarkMastered 允许已登录用户手动核销本人错题本中的 ACTIVE 记录。
func (h *Handler) handleMarkMastered(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		redirectWithMessage(w, r, "/login", "", "请先登录")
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
		redirectWithMessage(w, r, "/login", "", "请先登录")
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

// requireAdmin 管理员写操作统一前置守卫：未登录跳登录页，非管理员返回样式化 403 Forbidden。
func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) (*model.User, bool) {
	user := h.currentUser(r)
	if user == nil {
		redirectWithMessage(w, r, "/login", "", "请先登录管理员账号")
		return nil, false
	}
	if user.Role != model.RoleAdmin {
		h.renderErrorPage(w, r, http.StatusForbidden, "权限不足 (403)", "仅系统管理员可执行题库治理与配置变更。")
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
		redirectWithMessage(w, r, "/admin#subjects", "", "请求体积超限或格式无效")
		return
	}
	if _, err := h.quizSvc.CreateSubject(r.FormValue("name"), r.FormValue("description")); err != nil {
		redirectWithMessage(w, r, "/admin#subjects", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/admin#subjects", "已成功新增科目", "")
}

// handleAdminCreateQuestion 校验管理员录入的单道题目并上架发布。
func (h *Handler) handleAdminCreateQuestion(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/admin#create", "", "请求体积超限或格式无效")
		return
	}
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
		redirectWithMessage(w, r, "/admin#create", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/admin#manage", "新题目录入成功并已上架", "")
}

// handleAdminUpdateStatus 执行题目 PUBLISHED / ARCHIVED 软上下架切换（保护历史外键）。
func (h *Handler) handleAdminUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
	if err := r.ParseForm(); err != nil {
		redirectWithMessage(w, r, "/admin#manage", "", "表单请求格式无效")
		return
	}
	id := parseInt64(r.PathValue("id"))
	status := r.FormValue("status")
	if err := h.quizSvc.UpdateQuestionStatus(id, status); err != nil {
		redirectWithMessage(w, r, "/admin#manage", "", err.Error())
		return
	}
	actionText := "已下架"
	if strings.ToUpper(status) == model.QuestionStatusPublished {
		actionText = "已审核上架"
	}
	redirectWithMessage(w, r, "/admin#manage", fmt.Sprintf("题目 #%d %s", id, actionText), "")
}

// handleAdminImportJSON 接收 ≤2 MB 的 JSON 文件并触发全量预校验 + 单事务导题。
func (h *Handler) handleAdminImportJSON(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBodyBytes)
	if err := r.ParseMultipartForm(maxImportBodyBytes); err != nil {
		redirectWithMessage(w, r, "/admin#import", "", "导入文件不能超过 2 MB")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		redirectWithMessage(w, r, "/admin#import", "", "请先选择待导入的 .json 文件")
		return
	}
	defer file.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(file, maxImportBodyBytes+1))
	if err != nil {
		redirectWithMessage(w, r, "/admin#import", "", "读取导入文件失败")
		return
	}
	if len(rawBytes) > maxImportBodyBytes {
		redirectWithMessage(w, r, "/admin#import", "", "JSON 文件体积超过 2 MB 上限")
		return
	}

	var items []model.ImportQuestionItem
	if err := json.Unmarshal(rawBytes, &items); err != nil {
		redirectWithMessage(w, r, "/admin#import", "", "JSON 格式解析失败，请核对题单数组格式")
		return
	}

	count, err := h.quizSvc.ValidateAndImportQuestions(items, model.QuestionStatusPublished)
	if err != nil {
		redirectWithMessage(w, r, "/admin#import", "", err.Error())
		return
	}
	redirectWithMessage(w, r, "/admin#manage", fmt.Sprintf("批量校验通过，成功事务导入 %d 道题目", count), "")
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

type flashPayload struct {
	Msg string `json:"msg,omitempty"`
	Err string `json:"err,omitempty"`
}

// redirectWithMessage 使用一次性 HttpOnly Flash Cookie + 303 See Other 重定向，保持浏览器 URL 整洁。
func redirectWithMessage(w http.ResponseWriter, r *http.Request, target, msg, errMsg string) {
	if msg != "" || errMsg != "" {
		b, err := json.Marshal(flashPayload{Msg: msg, Err: errMsg})
		if err == nil {
			http.SetCookie(w, &http.Cookie{
				Name:     flashCookieName,
				Value:    base64.RawURLEncoding.EncodeToString(b),
				Path:     "/",
				MaxAge:   60,
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
			})
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// consumeFlash 读取并立即销毁一次性 Flash Cookie。
func consumeFlash(w http.ResponseWriter, r *http.Request) (msg, errMsg string) {
	c, err := r.Cookie(flashCookieName)
	if err != nil || c.Value == "" {
		return "", ""
	}
	// 读取即删除 Cookie，保证刷新页面不再重复弹出旧提示
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return "", ""
	}
	var fp flashPayload
	if err := json.Unmarshal(raw, &fp); err != nil {
		return "", ""
	}
	return fp.Msg, fp.Err
}

// parseInt64 安全解析非负整数参数，格式非法或负数时统一降级为 0。
func parseInt64(s string) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

// ensureNotNilError 辅助处理未用到 errors 包时的保留检查，保证编译整洁。
var _ = errors.Is
