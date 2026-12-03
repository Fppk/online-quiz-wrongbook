package mcp

import (
	"encoding/json"
	"net/http"
	"strings"

	"online-quiz-wrongbook/internal/model"
	"online-quiz-wrongbook/internal/service"
)

// ============================================================================
// M05（C12）：纯 Go 标准库 MCP Streamable HTTP (JSON-RPC 2.0) 服务端
// 对齐 Model Context Protocol 2025-11-25 / 2025-03-26 / 2024-11-05 规范：
//   - HTTP POST 约束（405 + Allow: POST）与 Media Type 检查；
//   - initialize 协议版本协商与 MCP-Protocol-Version 响应头；
//   - ping 心跳、JSON-RPC 通知 202 Accepted 无体响应；
//   - 工具清单含 title / annotations 与 JSON Schema，tools/call 返回 text + structuredContent。
// ============================================================================

// maxMCPBodyBytes 限制单个 MCP JSON-RPC 2.0 HTTP 请求体上限为 2 MB。
const maxMCPBodyBytes = 2 << 20

// latestProtocolVersion 定义本服务端优先协商的 MCP Streamable HTTP 协议版本。
const latestProtocolVersion = "2025-11-25"

// supportedProtocolVersions 列出服务端兼容响应的 MCP 协议修订版本。
var supportedProtocolVersions = map[string]bool{
	"2025-11-25": true,
	"2025-03-26": true,
	"2024-11-05": true,
}

// Server 实现基于 HTTP POST /mcp 的标准 MCP 协议服务处理器。
// 绝不在服务端内嵌商业大模型 API，实现零平台计费与零幻觉污染隔离。
type Server struct {
	authSvc *service.AuthService
	quizSvc *service.QuizService
}

// NewServer 构造绑定认证服务与题库服务的 MCP 端点处理器。
func NewServer(authSvc *service.AuthService, quizSvc *service.QuizService) *Server {
	return &Server{authSvc: authSvc, quizSvc: quizSvc}
}

// rpcRequest 定义符合 JSON-RPC 2.0 规范的通用请求信封。
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`          // 协议版本，固定为 "2.0"
	ID      json.RawMessage `json:"id,omitempty"`     // 请求关联标识（通知消息省略）
	Method  string          `json:"method"`           // MCP 方法名（initialize/ping/tools/list/tools/call）
	Params  json.RawMessage `json:"params,omitempty"` // 原始 JSON 参数载荷
}

// initializeParams 解析客户端 initialize 握手传递的协议版本与客户端信息。
type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
}

// rpcResponse 定义 JSON-RPC 2.0 标准响应结构。
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`          // 固定 "2.0"
	ID      json.RawMessage `json:"id"`               // 原样回显对应请求的 ID
	Result  any             `json:"result,omitempty"` // 成功结果载荷
	Error   *rpcError       `json:"error,omitempty"`  // 失败错误对象
}

// rpcError 封装 JSON-RPC 2.0 标准错误码及可读说明（如 -32001 未授权、-32003 权限不足）。
type rpcError struct {
	Code    int    `json:"code"`    // JSON-RPC 错误码
	Message string `json:"message"` // 错误描述信息
}

// toolCallParams 解析 tools/call 请求体中的工具名与入参对象。
type toolCallParams struct {
	Name      string          `json:"name"`                // 目标工具名称
	Arguments json.RawMessage `json:"arguments,omitempty"` // 工具调用参数 JSON 对象
}

// toolTextContent 表示 MCP 工具标准文本返回单元。
type toolTextContent struct {
	Type string `json:"type"` // 内容类型，固定为 "text"
	Text string `json:"text"` // JSON 序列化后的业务返回结果文本
}

// toolCallResult 封装 MCP 2025 tools/call 标准响应（兼容 text content 与 structuredContent）。
type toolCallResult struct {
	Content           []toolTextContent `json:"content"`                     // 兼容旧版客户端的可读 JSON 文本列表
	StructuredContent map[string]any    `json:"structuredContent,omitempty"` // MCP 2025 结构化 JSON 对象载荷
	IsError           bool              `json:"isError,omitempty"`           // 业务层是否报错标志
}

// ServeHTTP 解析 JSON-RPC 2.0 报文并遵循 MCP Streamable HTTP 规范分派各协议方法。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method Not Allowed: MCP endpoint accepts HTTP POST only", http.StatusMethodNotAllowed)
		return
	}

	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" && !strings.Contains(strings.ToLower(ct), "json") {
		http.Error(w, "Unsupported Media Type: expected application/json", http.StatusUnsupportedMediaType)
		return
	}

	protoHeader := negotiateProtocolVersion(r.Header.Get("MCP-Protocol-Version"))
	w.Header().Set("MCP-Protocol-Version", protoHeader)

	// 强制限制单次 MCP JSON 请求体 <=2MB，阻止恶意超大载荷拒绝服务
	r.Body = http.MaxBytesReader(w, r.Body, maxMCPBodyBytes)
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPCError(w, json.RawMessage("null"), -32700, "JSON-RPC 请求解析失败或超过 2 MB 上限")
		return
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		writeRPCError(w, req.ID, -32600, "仅支持 JSON-RPC 2.0 协议")
		return
	}

	// JSON-RPC 通知消息（省略 id，或以 notifications/ 开头）：
	// 按 MCP Streamable HTTP 规范返回 202 Accepted 且不写响应体。
	if len(req.ID) == 0 || strings.HasPrefix(req.Method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		var p initializeParams
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &p)
		}
		negotiated := negotiateProtocolVersion(p.ProtocolVersion)
		w.Header().Set("MCP-Protocol-Version", negotiated)
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": negotiated,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo": map[string]any{
				"name":    "online-quiz-wrongbook",
				"title":   "在线公开题库与个人错题刷题系统 MCP 服务",
				"version": "1.1.0",
			},
			"instructions": "请先调用 list_subjects 了解科目目录；携带个人 Bearer Token 调用 get_user_wrong_questions 与 get_user_subject_stats 获取专属薄弱错题并提供讲解；管理员令牌可调用 import_questions_draft 导入 ARCHIVED 待审核草稿。",
		})
	case "ping":
		writeRPCResult(w, req.ID, map[string]any{})
	case "tools/list":
		writeRPCResult(w, req.ID, map[string]any{"tools": toolDefinitions()})
	case "tools/call":
		s.handleToolCall(w, r, req)
	default:
		writeRPCError(w, req.ID, -32601, "未定义的 MCP 方法: "+req.Method)
	}
}

// negotiateProtocolVersion 按客户端声明选择最新受支持的 MCP 协议版本。
func negotiateProtocolVersion(requested string) string {
	requested = strings.TrimSpace(requested)
	if supportedProtocolVersions[requested] {
		return requested
	}
	return latestProtocolVersion
}

// handleToolCall 按契约执行 4 个受控 MCP 工具调用并强制校验身份归属权。
func (s *Server) handleToolCall(w http.ResponseWriter, r *http.Request, req rpcRequest) {
	var params toolCallParams
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		writeRPCError(w, req.ID, -32602, "tools/call 参数格式错误")
		return
	}

	switch params.Name {
	case "list_subjects":
		// 公开只读目录工具，无需个人令牌即可获取科目列表与题量
		subjects, err := s.quizSvc.ListSubjects()
		if err != nil {
			writeRPCError(w, req.ID, -32603, err.Error())
			return
		}
		writeToolJSONResult(w, req.ID, subjects, map[string]any{
			"subjects": subjects,
			"count":    len(subjects),
		})

	case "get_user_wrong_questions":
		user, ok := s.authenticateBearer(w, r, req.ID)
		if !ok {
			return
		}
		var args struct {
			SubjectID int64 `json:"subject_id"`
			Limit     int   `json:"limit"`
		}
		if len(params.Arguments) > 0 {
			_ = json.Unmarshal(params.Arguments, &args)
		}
		// 安全隔离：强制由令牌解析出的 user.ID 过滤本人待巩固错题视图，绝不信任客户端传参
		items, err := s.quizSvc.ListWrongQuestions(user.ID)
		if err != nil {
			writeRPCError(w, req.ID, -32603, err.Error())
			return
		}
		filtered := items
		if args.SubjectID > 0 {
			subjects, _ := s.quizSvc.ListSubjects()
			targetSub := ""
			for _, sub := range subjects {
				if sub.ID == args.SubjectID {
					targetSub = sub.Name
					break
				}
			}
			filtered = service.FilterWrongItems(items, targetSub, "")
			if targetSub == "" {
				filtered = nil
			}
		}
		if args.Limit > 0 && args.Limit < len(filtered) {
			filtered = filtered[:args.Limit]
		}
		writeToolJSONResult(w, req.ID, filtered, map[string]any{
			"items": filtered,
			"count": len(filtered),
		})

	case "get_user_subject_stats":
		user, ok := s.authenticateBearer(w, r, req.ID)
		if !ok {
			return
		}
		stats, err := s.quizSvc.GetUserSubjectStats(user.ID)
		if err != nil {
			writeRPCError(w, req.ID, -32603, err.Error())
			return
		}
		writeToolJSONResult(w, req.ID, stats, map[string]any{
			"stats": stats,
			"count": len(stats),
		})

	case "import_questions_draft":
		user, ok := s.authenticateBearer(w, r, req.ID)
		if !ok {
			return
		}
		// 角色隔离：严禁普通 student 令牌向题库写入草稿
		if user.Role != model.RoleAdmin {
			writeRPCError(w, req.ID, -32003, "权限不足：仅管理员令牌允许调用 import_questions_draft")
			return
		}
		var args struct {
			Questions []model.ImportQuestionItem `json:"questions"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil {
			writeRPCError(w, req.ID, -32602, "questions 参数解析失败")
			return
		}
		// 防幻觉隔离核心：AI 提交的变式题单强制硬编码入库为 ARCHIVED 草稿状态，
		// 必须由人类管理员登录 /admin 后台复核后点击上架方能对公域生效。
		cnt, err := s.quizSvc.ValidateAndImportQuestions(args.Questions, model.QuestionStatusArchived)
		if err != nil {
			writeRPCError(w, req.ID, -32602, err.Error())
			return
		}
		payload := map[string]any{
			"imported_count": cnt,
			"status":         model.QuestionStatusArchived,
			"message":        "草稿题单已安全写入，需管理员在 /admin 审核后手动上架",
		}
		writeToolJSONResult(w, req.ID, payload, payload)

	default:
		writeRPCError(w, req.ID, -32601, "未知工具: "+params.Name)
	}
}

// authenticateBearer 从 Authorization 请求头提取明文令牌，取 SHA-256 后绑定真实用户。
func (s *Server) authenticateBearer(w http.ResponseWriter, r *http.Request, id json.RawMessage) (model.User, bool) {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(authHeader, "Bearer ") {
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp"`)
		writeRPCError(w, id, -32001, "缺少有效 Authorization: Bearer <token> 访问令牌")
		return model.User{}, false
	}
	rawToken := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	user, err := s.authSvc.AuthenticateMCPToken(rawToken)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp", error="invalid_token"`)
		writeRPCError(w, id, -32001, "MCP 访问令牌无效或已失效")
		return model.User{}, false
	}
	return user, true
}

// toolDefinitions 返回遵循 MCP 2025 Schema 与 ToolAnnotations 规范的 4 个核心工具清单。
func toolDefinitions() []map[string]any {
	emptySchema := map[string]any{"type": "object", "properties": map[string]any{}}
	readOnlyAnno := map[string]any{
		"readOnlyHint":    true,
		"destructiveHint": false,
		"idempotentHint":  true,
		"openWorldHint":   false,
	}
	return []map[string]any{
		{
			"name":        "list_subjects",
			"title":       "获取公开科目列表",
			"description": "只读列出所有课程科目及当前已上架（PUBLISHED）题量，免令牌即可调用",
			"inputSchema": emptySchema,
			"annotations": readOnlyAnno,
		},
		{
			"name":        "get_user_wrong_questions",
			"title":       "读取个人待巩固错题",
			"description": "凭个人 Bearer 令牌读取本人处于 ACTIVE 状态的待巩固错题列表（严格按用户隔离，支持可选 subject_id 与 limit 过滤）",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"subject_id": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"description": "可选：按科目 ID 过滤本人错题",
					},
					"limit": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     200,
						"description": "可选：限制返回的错题条数上限",
					},
				},
			},
			"annotations": readOnlyAnno,
		},
		{
			"name":        "get_user_subject_stats",
			"title":       "获取分科目作答统计",
			"description": "凭个人 Bearer 令牌读取本人各科目的刷题次数、正确数与正确率统计",
			"inputSchema": emptySchema,
			"annotations": readOnlyAnno,
		},
		{
			"name":        "import_questions_draft",
			"title":       "批量导入变式草稿题单（仅管理员）",
			"description": "仅限管理员令牌批量导入变式草稿题单（<=500题），强制以 ARCHIVED 下架草稿状态入库等待人工审核",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"questions"},
				"properties": map[string]any{
					"questions": map[string]any{
						"type":     "array",
						"minItems": 1,
						"maxItems": 500,
						"items": map[string]any{
							"type":     "object",
							"required": []string{"subject", "q_type", "stem", "option_a", "option_b", "correct_answer"},
							"properties": map[string]any{
								"subject":        map[string]any{"type": "string"},
								"q_type":         map[string]any{"type": "string", "enum": []string{"SINGLE", "MULTI", "JUDGE"}},
								"stem":           map[string]any{"type": "string"},
								"option_a":       map[string]any{"type": "string"},
								"option_b":       map[string]any{"type": "string"},
								"option_c":       map[string]any{"type": "string"},
								"option_d":       map[string]any{"type": "string"},
								"correct_answer": map[string]any{"type": "string"},
								"explanation":    map[string]any{"type": "string"},
							},
						},
					},
				},
			},
			"annotations": map[string]any{
				"readOnlyHint":    false,
				"destructiveHint": false,
				"idempotentHint":  false,
				"openWorldHint":   false,
			},
		},
	}
}

// writeToolJSONResult 将业务结构格式化为可读缩进 JSON 文本及结构化对象响应。
func writeToolJSONResult(w http.ResponseWriter, id json.RawMessage, textPayload any, structured map[string]any) {
	b, _ := json.MarshalIndent(textPayload, "", "  ")
	writeRPCResult(w, id, toolCallResult{
		Content:           []toolTextContent{{Type: "text", Text: string(b)}},
		StructuredContent: structured,
	})
}

// writeRPCResult 输出标准 JSON-RPC 2.0 成功响应信封（确保空 ID 回填 null）。
func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(rpcResponse{JSONRPC: "2.0", ID: id, Result: result})
}

// writeRPCError 输出标准 JSON-RPC 2.0 错误响应信封，保留原始请求 ID 便于客户端追踪。
func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	})
}
