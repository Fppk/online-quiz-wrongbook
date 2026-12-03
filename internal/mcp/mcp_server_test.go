package mcp_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/mcp"
	"online-quiz-wrongbook/internal/service"
)

func setupMCPServer(t *testing.T) (*mcp.Server, *service.AuthService, *service.QuizService) {
	t.Helper()
	schemaPath := filepath.Join("..", "..", "db", "schema.sql")
	seedPath := filepath.Join("..", "..", "db", "seed_dev.sql")
	dbPath := filepath.Join(t.TempDir(), "mcp_test.db")
	db, err := dao.OpenAndInit(dbPath, schemaPath)
	if err != nil {
		t.Fatalf("初始化测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := dao.ExecSQLFile(db, seedPath); err != nil {
		t.Fatalf("加载测试种子失败: %v", err)
	}
	store := dao.NewSQLiteStore(db)
	authSvc := service.NewAuthService(store, service.NewSessionStore())
	quizSvc := service.NewQuizService(store)
	return mcp.NewServer(authSvc, quizSvc), authSvc, quizSvc
}

func TestMCPStreamableHTTPCompliance(t *testing.T) {
	srv, authSvc, quizSvc := setupMCPServer(t)

	// 1. 非 POST 请求必须返回 405 Method Not Allowed 且附带 Allow: POST
	recGet := httptest.NewRecorder()
	srv.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if recGet.Code != http.StatusMethodNotAllowed || recGet.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("GET /mcp 期望 405 + Allow: POST，实际 code=%d allow=%q", recGet.Code, recGet.Header().Get("Allow"))
	}

	// 2. initialize 协商 2025-11-25 协议版本并设置 MCP-Protocol-Version 响应头
	recInit := httptest.NewRecorder()
	reqInit := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`))
	reqInit.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(recInit, reqInit)
	if recInit.Code != http.StatusOK || recInit.Header().Get("MCP-Protocol-Version") != "2025-11-25" {
		t.Fatalf("initialize 协商失败: code=%d proto=%q body=%s", recInit.Code, recInit.Header().Get("MCP-Protocol-Version"), recInit.Body.String())
	}

	// 3. ping 返回空对象
	recPing := httptest.NewRecorder()
	reqPing := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	reqPing.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(recPing, reqPing)
	if recPing.Code != http.StatusOK || !strings.Contains(recPing.Body.String(), `"result":{}`) {
		t.Fatalf("ping 响应异常: %s", recPing.Body.String())
	}

	// 4. notifications/initialized 按 Streamable HTTP 返回 202 Accepted 空体
	recNotif := httptest.NewRecorder()
	reqNotif := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	reqNotif.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(recNotif, reqNotif)
	if recNotif.Code != http.StatusAccepted || recNotif.Body.Len() != 0 {
		t.Fatalf("通知消息期望 202 空体，实际 code=%d body=%q", recNotif.Code, recNotif.Body.String())
	}

	// 5. tools/list 包含 title 与 annotations
	recList := httptest.NewRecorder()
	reqList := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`))
	srv.ServeHTTP(recList, reqList)
	if !strings.Contains(recList.Body.String(), `"readOnlyHint":true`) || !strings.Contains(recList.Body.String(), `"title"`) {
		t.Fatalf("tools/list 缺少 MCP annotations 或 title: %s", recList.Body.String())
	}

	// 6. 未授权调用返回 -32001 且附带 WWW-Authenticate
	recUnauth := httptest.NewRecorder()
	reqUnauth := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_user_wrong_questions","arguments":{}}}`))
	srv.ServeHTTP(recUnauth, reqUnauth)
	if !strings.Contains(recUnauth.Header().Get("WWW-Authenticate"), "Bearer") || !strings.Contains(recUnauth.Body.String(), "-32001") {
		t.Fatalf("未授权错误头或错误码异常: hdr=%q body=%s", recUnauth.Header().Get("WWW-Authenticate"), recUnauth.Body.String())
	}

	// 7. 个人错题查询支持 structuredContent 及 subject_id / limit 过滤
	_, _, _, _, _ = quizSvc.SubmitAnswer(2, 1, []string{"A"}) // 科目 1 答错
	_, _, _, _, _ = quizSvc.SubmitAnswer(2, 5, []string{"D"}) // 科目 2 答错
	tok, err := authSvc.GenerateAPIToken(2)
	if err != nil {
		t.Fatal(err)
	}

	recCall := httptest.NewRecorder()
	reqCall := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_user_wrong_questions","arguments":{"subject_id":1,"limit":1}}}`))
	reqCall.Header.Set("Authorization", "Bearer "+tok)
	srv.ServeHTTP(recCall, reqCall)
	bodyBytes, _ := io.ReadAll(recCall.Body)
	var parsed struct {
		Result struct {
			StructuredContent struct {
				Count int `json:"count"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil || parsed.Result.StructuredContent.Count != 1 {
		t.Fatalf("structuredContent 或参数过滤异常: body=%s err=%v", string(bodyBytes), err)
	}
}
