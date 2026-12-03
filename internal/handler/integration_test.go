package handler_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/handler"
	"online-quiz-wrongbook/internal/mcp"
	"online-quiz-wrongbook/internal/model"
	"online-quiz-wrongbook/internal/service"
)

func setupTestServer(t *testing.T) (*httptest.Server, *service.AuthService, *service.QuizService, dao.Store) {
	t.Helper()
	schemaPath := filepath.Join("..", "..", "db", "schema.sql")
	seedPath := filepath.Join("..", "..", "db", "seed_dev.sql")

	// 使用临时文件库验证真实 WAL + 外键 + 并发读写稳定性
	dbPath := filepath.Join(t.TempDir(), "e2e_test.db")
	db, err := dao.OpenAndInit(dbPath, schemaPath)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := dao.ExecSQLFile(db, seedPath); err != nil {
		t.Fatalf("加载测试种子失败: %v", err)
	}

	store := dao.NewSQLiteStore(db)
	authSvc := service.NewAuthService(store, service.NewSessionStore())
	quizSvc := service.NewQuizService(store)
	mcpSrv := mcp.NewServer(authSvc, quizSvc)

	tpls, err := handler.LoadTemplates(filepath.Join("..", "..", "templates"))
	if err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	h := handler.NewHandler(
		authSvc,
		quizSvc,
		mcpSrv,
		tpls,
		handler.WithStaticFS(os.DirFS(filepath.Join("..", "..", "static"))),
		handler.WithDevMode(true),
		handler.WithDBPinger(db),
	)

	srv := httptest.NewServer(h.Routes())
	t.Cleanup(srv.Close)
	return srv, authSvc, quizSvc, store
}

func newClientNoRedirect(t *testing.T) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	return &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func TestEndToEndPRGWrongBookAndPublicDTO(t *testing.T) {
	srv, _, quizSvc, _ := setupTestServer(t)

	// 1. 公开只读 JSON 接口必须脱敏：不得包含 correct_answer 与 explanation
	resp, err := http.Get(srv.URL + "/api/questions")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("访问公开 API 失败: err=%v status=%v", err, resp.Status)
	}
	apiBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(apiBody), "correct_answer") || strings.Contains(string(apiBody), "explanation") {
		t.Fatalf("公开接口严重泄露答案或解析字段: %s", apiBody)
	}
	var dtos []model.PublicQuestionDTO
	if err := json.Unmarshal(apiBody, &dtos); err != nil || len(dtos) != 12 {
		t.Fatalf("公开 DTO 解析异常: len=%d err=%v", len(dtos), err)
	}

	// 2. 游客免登录访问 /practice 并提交答错：返回 303 PRG 重定向且不污染数据库
	guest := newClientNoRedirect(t)
	gResp, err := guest.PostForm(srv.URL+"/practice/submit", url.Values{
		"question_id": {"1"},
		"answer":      {"A"},
	})
	if err != nil || gResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("游客 PRG 重定向期望 303，实际: %v err=%v", gResp.StatusCode, err)
	}
	loc := gResp.Header.Get("Location")
	_ = gResp.Body.Close()
	if !strings.Contains(loc, "guest_ok=0") || strings.Contains(loc, "record_id=") {
		t.Fatalf("游客重定向参数异常: %s", loc)
	}

	// 3. 学习者登录验证 HttpOnly + SameSite=Lax 属性，答错入错题本 -> 重刷答对自动消错
	stuClient := newClientNoRedirect(t)
	loginResp, err := stuClient.PostForm(srv.URL+"/login", url.Values{
		"username": {"student1"},
		"password": {"Student123!"},
	})
	if err != nil || loginResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("student1 登录失败: %v err=%v", loginResp.StatusCode, err)
	}
	_ = loginResp.Body.Close()
	var sessCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == "quiz_session" {
			sessCookie = c
		}
	}
	if sessCookie == nil || !sessCookie.HttpOnly || sessCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("会话 Cookie 安全属性不符合契约: %+v", sessCookie)
	}

	// 第 1 题答错（正确答案是 B，传入 A）-> 303 PRG 返回 record_id
	subResp, err := stuClient.PostForm(srv.URL+"/practice/submit", url.Values{
		"question_id": {"1"},
		"answer":      {"A"},
	})
	if err != nil || subResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("学习者提交失败: %v", subResp.StatusCode)
	}
	subLoc := subResp.Header.Get("Location")
	_ = subResp.Body.Close()
	if !strings.Contains(subLoc, "record_id=") {
		t.Fatalf("已登录用户提交未返回 record_id: %s", subLoc)
	}

	// 查看 /wrong-book 页面应展示第 1 题
	wbResp, _ := stuClient.Get(srv.URL + "/wrong-book")
	wbHTML, _ := io.ReadAll(wbResp.Body)
	_ = wbResp.Body.Close()
	if !strings.Contains(string(wbHTML), "#1 ") {
		t.Fatalf("错题本未出现答错的第 1 题")
	}

	// 重刷第 1 题答对 B -> 自动触发器核销 MASTERED
	reResp, _ := stuClient.PostForm(srv.URL+"/practice/submit", url.Values{
		"question_id": {"1"},
		"answer":      {"B"},
		"mode":        {"wrong"},
	})
	_ = reResp.Body.Close()
	wrongs, _ := quizSvc.ListWrongQuestions(2)
	if len(wrongs) != 0 {
		t.Fatalf("重刷答对后错题本应已自动清空，实际: %+v", wrongs)
	}
}

func TestSecurityXSSMaxBytesRBACAndMCPIsolation(t *testing.T) {
	srv, authSvc, quizSvc, _ := setupTestServer(t)

	// 1. 注册新用户 learnerA 与管理员登录后测 XSS 转义、权限阻断及大包体截断
	clientA := newClientNoRedirect(t)
	rResp, _ := clientA.PostForm(srv.URL+"/register", url.Values{
		"username": {"learnerA"},
		"password": {"Pass1234"},
	})
	_ = rResp.Body.Close()
	lResp, _ := clientA.PostForm(srv.URL+"/login", url.Values{
		"username": {"learnerA"},
		"password": {"Pass1234"},
	})
	_ = lResp.Body.Close()

	// 普通用户访问 /admin 必须 403 Forbidden
	admDeny, _ := clientA.Get(srv.URL + "/admin")
	_ = admDeny.Body.Close()
	if admDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("普通用户访问管理后台必须返回 403，实际: %d", admDeny.StatusCode)
	}

	// 普通 POST 超 64 KB 拒绝截断，并通过一次性 quiz_flash Cookie 在重定向页提示错误且保持 URL 干净
	oversize := strings.Repeat("x", 70*1024)
	overResp, _ := clientA.PostForm(srv.URL+"/practice/submit", url.Values{
		"question_id": {"1"},
		"answer":      {oversize},
	})
	overLoc := overResp.Header.Get("Location")
	_ = overResp.Body.Close()
	if strings.Contains(overLoc, "err=") {
		t.Fatalf("Flash 提示不应拼接到重定向 URL 中: %s", overLoc)
	}
	flashFollow, _ := clientA.Get(srv.URL + overLoc)
	flashHTML, _ := io.ReadAll(flashFollow.Body)
	_ = flashFollow.Body.Close()
	if !strings.Contains(string(flashHTML), "超限") {
		t.Fatalf("超过 64 KB 表单应触发 MaxBytesReader 拦截并在重定向页面渲染错误提示")
	}

	// 管理员登录并录入含 <script> 的题目验证模板自动 HTML 转义
	admClient := newClientNoRedirect(t)
	admLogin, _ := admClient.PostForm(srv.URL+"/login", url.Values{
		"username": {"admin"},
		"password": {"Admin123!"},
	})
	_ = admLogin.Body.Close()
	createResp, _ := admClient.PostForm(srv.URL+"/admin/questions", url.Values{
		"subject_id":     {"1"},
		"q_type":         {"SINGLE"},
		"stem":           {`<script>alert("xss")</script>测试题`},
		"option_a":       {"安全A"},
		"option_b":       {"安全B"},
		"correct_answer": {"A"},
	})
	_ = createResp.Body.Close()

	idxResp, _ := http.Get(srv.URL + "/")
	idxHTML, _ := io.ReadAll(idxResp.Body)
	_ = idxResp.Body.Close()
	if strings.Contains(string(idxHTML), `<script>alert("xss")</script>`) {
		t.Fatalf("页面未执行 XSS 上下文 HTML 转义")
	}
	if !strings.Contains(string(idxHTML), `&lt;script&gt;alert`) {
		t.Fatalf("预期题干以转义形式安全展示")
	}

	// 管理员表单上传批量 JSON 导题文件（含正确 2 题）
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "batch.json")
	_, _ = fw.Write([]byte(`[{"subject":"软件工程","q_type":"JUDGE","stem":"批导新题1","option_a":"正确","option_b":"错误","correct_answer":"A"}]`))
	_ = mw.Close()
	reqImp, _ := http.NewRequest(http.MethodPost, srv.URL+"/admin/questions/import", &body)
	reqImp.Header.Set("Content-Type", mw.FormDataContentType())
	impResp, err := admClient.Do(reqImp)
	if err != nil || impResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("管理员文件批量导入失败: err=%v status=%v", err, impResp.StatusCode)
	}
	_ = impResp.Body.Close()

	// 2. MCP JSON-RPC 2.0 鉴权隔离与防 AI 幻觉草稿导入测试
	// 给 learnerA（ID=3）写入 1 条错题，student1（ID=2）无错题 -> student1 令牌不能看到 learnerA 的错题
	_, _, _, _, _ = quizSvc.SubmitAnswer(3, 2, []string{"D"})
	learnerATok, _ := authSvc.GenerateAPIToken(3)
	stu1Tok, _ := authSvc.GenerateAPIToken(2)
	admTok, _ := authSvc.GenerateAPIToken(1)

	// 验证 tools/list 返回 4 个标准工具及公开 list_subjects 调用
	toolsRes := callMCP(t, srv.URL, "", `{"jsonrpc":"2.0","id":10,"method":"tools/list"}`)
	if !strings.Contains(toolsRes, "get_user_wrong_questions") || !strings.Contains(toolsRes, "import_questions_draft") {
		t.Fatalf("tools/list 缺失关键工具定义: %s", toolsRes)
	}
	subsRes := callMCP(t, srv.URL, "", `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"list_subjects","arguments":{}}}`)
	if !strings.Contains(subsRes, "软件工程") {
		t.Fatalf("list_subjects 返回异常: %s", subsRes)
	}
	statsRes := callMCP(t, srv.URL, learnerATok, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"get_user_subject_stats","arguments":{}}}`)
	if !strings.Contains(statsRes, "total_attempts") {
		t.Fatalf("get_user_subject_stats 返回异常: %s", statsRes)
	}
	stuWrongsRes := callMCP(t, srv.URL, stu1Tok, `{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"get_user_wrong_questions","arguments":{}}}`)
	if strings.Contains(stuWrongsRes, "需求分析阶段") {
		t.Fatalf("student1 的 MCP 令牌不应读取到 learnerA 的错题: %s", stuWrongsRes)
	}

	// 无令牌调用 get_user_wrong_questions 必须返回 -32001
	resNoTok := callMCP(t, srv.URL, "", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_user_wrong_questions","arguments":{}}}`)
	if !strings.Contains(resNoTok, "-32001") {
		t.Fatalf("无令牌调用个人工具应当拒绝: %s", resNoTok)
	}

	// student 令牌调用 import_questions_draft 必须返回 -32003 权限不足
	resStuDraft := callMCP(t, srv.URL, stu1Tok, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"import_questions_draft","arguments":{"questions":[{"subject":"软件工程","q_type":"JUDGE","stem":"越权草稿","option_a":"正确","option_b":"错误","correct_answer":"A"}]}}}`)
	if !strings.Contains(resStuDraft, "-32003") {
		t.Fatalf("普通学生令牌严禁导入草稿题单: %s", resStuDraft)
	}

	// admin 令牌调用 import_questions_draft -> 必须强制 ARCHIVED 草稿入库，不出现在公域 /api/questions
	resAdmDraft := callMCP(t, srv.URL, admTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"import_questions_draft","arguments":{"questions":[{"subject":"软件工程","q_type":"JUDGE","stem":"AI草稿待审题","option_a":"正确","option_b":"错误","correct_answer":"A"}]}}}`)
	if !strings.Contains(resAdmDraft, "ARCHIVED") {
		t.Fatalf("管理员 MCP 导入草稿应返回 ARCHIVED 状态: %s", resAdmDraft)
	}
	pubDTOs, _ := quizSvc.ListPublicQuestionsDTO(0, "")
	for _, dto := range pubDTOs {
		if dto.Stem == "AI草稿待审题" {
			t.Fatalf("MCP 导入的草稿题目绝不允许未审先上架")
		}
	}
}

func TestConcurrentReadWriteNoSQLiteLock(t *testing.T) {
	srv, _, _, _ := setupTestServer(t)

	// 并发 16 个协程交替执行只读 /practice、/api/questions 与登录写流水，检验无 database is locked
	stu := newClientNoRedirect(t)
	lResp, _ := stu.PostForm(srv.URL+"/login", url.Values{"username": {"student1"}, "password": {"Student123!"}})
	_ = lResp.Body.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r1, err := http.Get(srv.URL + "/api/questions")
			if err != nil {
				errs <- err
				return
			}
			_ = r1.Body.Close()

			ans := "A"
			if idx%2 == 0 {
				ans = "B"
			}
			r2, err := stu.PostForm(srv.URL+"/practice/submit", url.Values{
				"question_id": {"1"},
				"answer":      {ans},
			})
			if err != nil {
				errs <- err
				return
			}
			_ = r2.Body.Close()
			if r2.StatusCode != http.StatusSeeOther {
				errs <- fmt.Errorf("并发写入期望 303，实际: %d", r2.StatusCode)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发读写出现异常: %v", err)
	}
}

func callMCP(t *testing.T, baseURL, bearer, body string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求 MCP 失败: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestSecurityHeadersCSRFAndStyledErrorPages(t *testing.T) {
	srv, _, _, _ := setupTestServer(t)

	// 1. OWASP 安全响应头与严格 CSP 验证
	homeResp, err := http.Get(srv.URL + "/")
	if err != nil || homeResp.StatusCode != http.StatusOK {
		t.Fatalf("首页访问失败: err=%v status=%v", err, homeResp.Status)
	}
	homeBody, _ := io.ReadAll(homeResp.Body)
	_ = homeResp.Body.Close()
	if homeResp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		homeResp.Header.Get("X-Frame-Options") != "DENY" ||
		!strings.Contains(homeResp.Header.Get("Content-Security-Policy"), "script-src 'self'") ||
		homeResp.Header.Get("X-Request-Id") == "" {
		t.Fatalf("安全响应头或请求追踪头缺失: %+v", homeResp.Header)
	}
	if strings.Contains(string(homeBody), "style=") {
		t.Fatalf("首页 HTML 不应含违反严格 CSP 的内联 style 属性")
	}

	// 2. 静态 CSS / JS 资源服务校验
	for _, asset := range []struct {
		path string
		ct   string
	}{
		{"/static/app.css", "text/css"},
		{"/static/app.js", "javascript"},
	} {
		ar, err := http.Get(srv.URL + asset.path)
		if err != nil || ar.StatusCode != http.StatusOK {
			t.Fatalf("静态资源 %s 访问失败: err=%v status=%v", asset.path, err, ar.Status)
		}
		_ = ar.Body.Close()
		if !strings.Contains(ar.Header.Get("Content-Type"), asset.ct) {
			t.Fatalf("静态资源 %s Content-Type 异常: %s", asset.path, ar.Header.Get("Content-Type"))
		}
	}

	// 3. 登录页 / 统计页必须附带 Cache-Control: no-store
	stu := newClientNoRedirect(t)
	lResp, _ := stu.PostForm(srv.URL+"/login", url.Values{"username": {"student1"}, "password": {"Student123!"}})
	_ = lResp.Body.Close()
	statsResp, _ := stu.Get(srv.URL + "/stats")
	_ = statsResp.Body.Close()
	if !strings.Contains(statsResp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("个人统计页必须禁止缓存，实际 Cache-Control=%q", statsResp.Header.Get("Cache-Control"))
	}

	// 4. Go 1.25 CrossOriginProtection：伪造跨站 POST 被拦截为 403，/mcp 仍正常放行
	csrfReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/practice/submit", strings.NewReader("question_id=1&answer=B"))
	csrfReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfResp, err := http.DefaultClient.Do(csrfReq)
	if err != nil {
		t.Fatalf("发送 CSRF 测试请求失败: %v", err)
	}
	_ = csrfResp.Body.Close()
	if csrfResp.StatusCode != http.StatusForbidden {
		t.Fatalf("跨站表单写请求应返回 403 Forbidden，实际: %d", csrfResp.StatusCode)
	}

	// 5. 未知路径返回样式化 404 HTML 页，未知 /api/* 返回 RFC 9457 404 Problem JSON
	notFoundHTML, _ := http.Get(srv.URL + "/no-such-page")
	_ = notFoundHTML.Body.Close()
	if notFoundHTML.StatusCode != http.StatusNotFound || !strings.Contains(notFoundHTML.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("网页 404 响应异常: %d %s", notFoundHTML.StatusCode, notFoundHTML.Header.Get("Content-Type"))
	}
	notFoundAPI, _ := http.Get(srv.URL + "/api/no-such-endpoint")
	_ = notFoundAPI.Body.Close()
	if notFoundAPI.StatusCode != http.StatusNotFound || !strings.Contains(notFoundAPI.Header.Get("Content-Type"), "application/problem+json") {
		t.Fatalf("API 404 应返回 RFC 9457 problem+json: %d %s", notFoundAPI.StatusCode, notFoundAPI.Header.Get("Content-Type"))
	}
}

func TestRESTStandardsProblemDetailsETagAndOpenAPI(t *testing.T) {
	srv, _, _, _ := setupTestServer(t)

	// 1. /healthz 健康检查
	hzResp, err := http.Get(srv.URL + "/healthz")
	if err != nil || hzResp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz 异常: err=%v status=%v", err, hzResp.Status)
	}
	_ = hzResp.Body.Close()

	// 2. /api/openapi.json 自描述规范
	oaResp, _ := http.Get(srv.URL + "/api/openapi.json")
	oaBody, _ := io.ReadAll(oaResp.Body)
	_ = oaResp.Body.Close()
	if oaResp.StatusCode != http.StatusOK || !strings.Contains(string(oaBody), `"3.1.0"`) {
		t.Fatalf("OpenAPI 3.1.0 文档返回异常: %d", oaResp.StatusCode)
	}

	// 3. RFC 9457 参数校验错误
	badResp, _ := http.Get(srv.URL + "/api/questions?q_type=INVALID&subject_id=-5")
	badBody, _ := io.ReadAll(badResp.Body)
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest || !strings.Contains(badResp.Header.Get("Content-Type"), "application/problem+json") {
		t.Fatalf("非法查询应返回 400 application/problem+json: %d %s", badResp.StatusCode, badResp.Header.Get("Content-Type"))
	}
	var prob handler.ProblemDetail
	if err := json.Unmarshal(badBody, &prob); err != nil || len(prob.InvalidParams) != 2 {
		t.Fatalf("RFC 9457 ProblemDetail 解析或校验字段数异常: %+v err=%v", prob, err)
	}

	// 4. ETag 条件缓存与 304 Not Modified + 分页 Link 头
	listResp, _ := http.Get(srv.URL + "/api/questions?limit=5&offset=5")
	_ = listResp.Body.Close()
	etag := listResp.Header.Get("ETag")
	if listResp.Header.Get("X-Total-Count") != "12" || etag == "" || !strings.Contains(listResp.Header.Get("Link"), `rel="next"`) {
		t.Fatalf("分页头或 ETag 缺失: %+v", listResp.Header)
	}

	req304, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/questions?limit=5&offset=5", nil)
	req304.Header.Set("If-None-Match", etag)
	resp304, _ := http.DefaultClient.Do(req304)
	_ = resp304.Body.Close()
	if resp304.StatusCode != http.StatusNotModified {
		t.Fatalf("命中 If-None-Match ETag 应返回 304，实际: %d", resp304.StatusCode)
	}

	// 5. /api/v1/subjects 与 /api/v1/questions/{id} 标准化信封
	v1Sub, _ := http.Get(srv.URL + "/api/v1/subjects")
	v1SubBody, _ := io.ReadAll(v1Sub.Body)
	_ = v1Sub.Body.Close()
	if v1Sub.StatusCode != http.StatusOK || !strings.Contains(string(v1SubBody), `"meta"`) {
		t.Fatalf("/api/v1/subjects 异常: %d %s", v1Sub.StatusCode, v1SubBody)
	}

	v1DetailOK, _ := http.Get(srv.URL + "/api/v1/questions/1")
	_ = v1DetailOK.Body.Close()
	if v1DetailOK.StatusCode != http.StatusOK {
		t.Fatalf("/api/v1/questions/1 应返回 200，实际: %d", v1DetailOK.StatusCode)
	}

	v1DetailMiss, _ := http.Get(srv.URL + "/api/v1/questions/999999")
	_ = v1DetailMiss.Body.Close()
	if v1DetailMiss.StatusCode != http.StatusNotFound || !strings.Contains(v1DetailMiss.Header.Get("Content-Type"), "application/problem+json") {
		t.Fatalf("不存在题目详情应返回 404 Problem JSON: %d", v1DetailMiss.StatusCode)
	}
}
