package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/model"
	"online-quiz-wrongbook/internal/service"
)

// ============================================================================
// M05（REST / OpenAPI / RFC 9457 标准接口扩展）：
//   - RFC 9457 Problem Details (application/problem+json)
//   - RFC 9110 条件缓存（ETag / If-None-Match -> 304 Not Modified）
//   - RFC 8288 分页 Link 头与 X-Total-Count
//   - /healthz 健康探活、/api/v1/* 标准化资源与 /api/openapi.json 自描述规范
// ============================================================================

// InvalidParam 描述 RFC 9457 参数校验失败字段详情。
type InvalidParam struct {
	Name   string `json:"name"`   // 异常字段名
	Reason string `json:"reason"` // 具体校验失败说明
}

// ProblemDetail 封装符合 RFC 9457 (obsoletes RFC 7807) 的标准 API 错误响应载荷。
type ProblemDetail struct {
	Type          string         `json:"type"`                     // 问题类型 URI
	Title         string         `json:"title"`                    // 标准 HTTP 状态短标题
	Status        int            `json:"status"`                   // HTTP 状态码
	Detail        string         `json:"detail"`                   // 本次请求错误细节说明
	Instance      string         `json:"instance,omitempty"`       // 触发错误的请求路径
	RequestID     string         `json:"request_id,omitempty"`     // 对应 X-Request-Id 追踪标识
	InvalidParams []InvalidParam `json:"invalid_params,omitempty"` // 精细字段级错误列表
}

// writeProblem 输出遵循 RFC 9457 的 application/problem+json 错误响应。
func writeProblem(w http.ResponseWriter, r *http.Request, status int, typeSlug, detail string, invalid ...InvalidParam) {
	if typeSlug == "" {
		typeSlug = "about:blank"
	} else if !strings.Contains(typeSlug, ":") {
		typeSlug = "/errors/" + typeSlug
	}
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ProblemDetail{
		Type:          typeSlug,
		Title:         http.StatusText(status),
		Status:        status,
		Detail:        detail,
		Instance:      r.URL.Path,
		RequestID:     RequestIDFromContext(r.Context()),
		InvalidParams: invalid,
	})
}

// writeJSONWithETag 序列化载荷并计算强 ETag，支持 If-None-Match 命中返回 304 Not Modified。
func writeJSONWithETag(w http.ResponseWriter, r *http.Request, payload any, cacheControl string, extraHeaders map[string]string) {
	body, err := json.Marshal(payload)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "encode-error", "JSON 序列化失败")
		return
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`

	for k, v := range extraHeaders {
		if v != "" {
			w.Header().Set(k, v)
		}
	}
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Vary", "Accept-Encoding")

	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && etagMatches(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func etagMatches(headerVal, currentETag string) bool {
	if headerVal == "*" {
		return true
	}
	for _, part := range strings.Split(headerVal, ",") {
		if strings.TrimSpace(part) == currentETag {
			return true
		}
	}
	return false
}

// handleHealthz 检查服务存活与 SQLite 数据库连通性，符合云原生 / 课程运维探活标准。
func (h *Handler) handleHealthz(w http.ResponseWriter, r *http.Request) {
	dbStatus := "up"
	if h.dbPinger != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := h.dbPinger.PingContext(ctx); err != nil {
			writeProblem(w, r, http.StatusServiceUnavailable, "database-unavailable", "SQLite 存储连接不可用")
			return
		}
	}
	mode := "release"
	if h.devMode {
		mode = "dev"
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":   "ok",
		"database": dbStatus,
		"mode":     mode,
		"time":     time.Now().Format(time.RFC3339),
	})
}

// handlePublicQuestionsAPI 提供无登录公开只读接口（100% 兼容契约数组形态，增加严格入参校验、ETag 与分页头）。
func (h *Handler) handlePublicQuestionsAPI(w http.ResponseWriter, r *http.Request) {
	subID, qType, keyword, invalid := parseQuestionFilterQuery(r)
	limit, okLim, limErr := parseBoundedInt(r.URL.Query().Get("limit"), 0, 1, 200)
	offset, okOff, offErr := parseBoundedInt(r.URL.Query().Get("offset"), 0, 0, 100000)
	if !okLim {
		invalid = append(invalid, InvalidParam{Name: "limit", Reason: limErr})
	}
	if !okOff {
		invalid = append(invalid, InvalidParam{Name: "offset", Reason: offErr})
	}
	if len(invalid) > 0 {
		writeProblem(w, r, http.StatusBadRequest, "invalid-query", "查询参数不合法", invalid...)
		return
	}

	questions, err := h.quizSvc.ListPublicQuestions(subID, qType)
	if err != nil && !errors.Is(err, dao.ErrNotFound) {
		writeProblem(w, r, http.StatusInternalServerError, "query-failed", "查询公开题库失败")
		return
	}
	questions = service.FilterQuestionsByKeyword(questions, "", keyword)

	dtos := make([]model.PublicQuestionDTO, 0, len(questions))
	for _, q := range questions {
		dtos = append(dtos, q.ToPublicDTO())
	}

	total := len(dtos)
	sliced := dtos
	if offset >= total {
		sliced = []model.PublicQuestionDTO{}
	} else {
		end := total
		if limit > 0 && offset+limit < end {
			end = offset + limit
		}
		sliced = dtos[offset:end]
	}

	headers := map[string]string{
		"X-Total-Count": strconv.Itoa(total),
	}
	if limit > 0 {
		headers["Link"] = buildOffsetLinkHeader(r.URL, total, limit, offset)
	}
	writeJSONWithETag(w, r, sliced, "public, max-age=30", headers)
}

// handleV1SubjectsAPI 返回标准化信封格式科目列表（GET /api/v1/subjects）。
func (h *Handler) handleV1SubjectsAPI(w http.ResponseWriter, r *http.Request) {
	subjects, err := h.quizSvc.ListSubjects()
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "query-failed", "查询科目列表失败")
		return
	}
	if subjects == nil {
		subjects = []model.Subject{}
	}
	writeJSONWithETag(w, r, map[string]any{
		"data": subjects,
		"meta": map[string]any{"total": len(subjects)},
	}, "public, max-age=30", map[string]string{
		"X-Total-Count": strconv.Itoa(len(subjects)),
	})
}

// handleV1QuestionsAPI 返回带分页信封、总数及 RFC 8288 Link 头的公开题目清单（GET /api/v1/questions）。
func (h *Handler) handleV1QuestionsAPI(w http.ResponseWriter, r *http.Request) {
	subID, qType, keyword, invalid := parseQuestionFilterQuery(r)
	page, okPage, pageErr := parseBoundedInt(r.URL.Query().Get("page"), 1, 1, 10000)
	pageSize, okSize, sizeErr := parseBoundedInt(r.URL.Query().Get("page_size"), 20, 1, 100)
	if !okPage {
		invalid = append(invalid, InvalidParam{Name: "page", Reason: pageErr})
	}
	if !okSize {
		invalid = append(invalid, InvalidParam{Name: "page_size", Reason: sizeErr})
	}
	if len(invalid) > 0 {
		writeProblem(w, r, http.StatusBadRequest, "invalid-query", "分页或筛选参数不合法", invalid...)
		return
	}

	questions, err := h.quizSvc.ListPublicQuestions(subID, qType)
	if err != nil && !errors.Is(err, dao.ErrNotFound) {
		writeProblem(w, r, http.StatusInternalServerError, "query-failed", "查询题库失败")
		return
	}
	questions = service.FilterQuestionsByKeyword(questions, "", keyword)

	total := len(questions)
	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	start := (page - 1) * pageSize
	paged := []model.PublicQuestionDTO{}
	if start < total {
		end := start + pageSize
		if end > total {
			end = total
		}
		paged = make([]model.PublicQuestionDTO, 0, end-start)
		for _, q := range questions[start:end] {
			paged = append(paged, q.ToPublicDTO())
		}
	}

	headers := map[string]string{
		"X-Total-Count": strconv.Itoa(total),
		"Link":          buildPageLinkHeader(r.URL, page, pageSize, totalPages),
	}
	writeJSONWithETag(w, r, map[string]any{
		"data": paged,
		"meta": map[string]any{
			"total":       total,
			"page":        page,
			"page_size":   pageSize,
			"total_pages": totalPages,
		},
	}, "public, max-age=30", headers)
}

// handleV1QuestionDetailAPI 按 ID 获取单道已上架脱敏题目详情（GET /api/v1/questions/{id}）。
func (h *Handler) handleV1QuestionDetailAPI(w http.ResponseWriter, r *http.Request) {
	rawID := r.PathValue("id")
	id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil || id <= 0 {
		writeProblem(w, r, http.StatusBadRequest, "invalid-path-param", "题目 ID 必须为正整数", InvalidParam{
			Name: "id", Reason: "must be a positive integer",
		})
		return
	}
	dtos, err := h.quizSvc.ListPublicQuestionsDTO(0, "")
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "query-failed", "查询题目详情失败")
		return
	}
	for _, dto := range dtos {
		if dto.ID == id {
			writeJSONWithETag(w, r, map[string]any{"data": dto}, "public, max-age=30", nil)
			return
		}
	}
	writeProblem(w, r, http.StatusNotFound, "question-not-found", fmt.Sprintf("编号为 %d 的已上架题目不存在", id))
}

// handleOpenAPI 输出遵循 OpenAPI 3.1.0 标准的接口自描述文档。
func (h *Handler) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	spec := map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "在线公开题库与个人错题刷题系统 API",
			"version":     "1.1.0",
			"description": "面向高校课程自主刷题系统的只读脱敏题库 API、健康探活及标准 MCP Streamable HTTP 接口规范（错误统一遵循 RFC 9457 application/problem+json）。",
		},
		"paths": map[string]any{
			"/healthz": map[string]any{
				"get": map[string]any{
					"summary": "服务与 SQLite 健康探活",
					"responses": map[string]any{
						"200": map[string]any{"description": "服务及数据库正常"},
						"503": map[string]any{"description": "数据库连接异常 (RFC 9457)"},
					},
				},
			},
			"/api/questions": map[string]any{
				"get": map[string]any{
					"summary":     "公开脱敏题库列表（兼容契约数组格式，支持 ETag / limit / offset）",
					"description": "严格剔除 correct_answer 与 explanation；支持条件缓存 304 与 RFC 8288 Link 头。",
					"responses": map[string]any{
						"200": map[string]any{"description": "PublicQuestionDTO 数组"},
						"304": map[string]any{"description": "命中 ETag 缓存"},
						"400": map[string]any{"description": "查询参数不合法 (RFC 9457)"},
					},
				},
			},
			"/api/v1/subjects": map[string]any{
				"get": map[string]any{
					"summary":   "标准化科目列表（含各科已上架题量）",
					"responses": map[string]any{"200": map[string]any{"description": "{data, meta} 信封"}},
				},
			},
			"/api/v1/questions": map[string]any{
				"get": map[string]any{
					"summary":   "标准化分页脱敏题库列表",
					"responses": map[string]any{"200": map[string]any{"description": "{data, meta} 分页信封"}},
				},
			},
			"/api/v1/questions/{id}": map[string]any{
				"get": map[string]any{
					"summary": "查询单道已上架脱敏题目",
					"responses": map[string]any{
						"200": map[string]any{"description": "PublicQuestionDTO 详情"},
						"404": map[string]any{"description": "题目不存在或已下架 (RFC 9457)"},
					},
				},
			},
			"/mcp": map[string]any{
				"post": map[string]any{
					"summary":   "MCP Streamable HTTP (JSON-RPC 2.0) 服务端点",
					"responses": map[string]any{"200": map[string]any{"description": "JSON-RPC 2.0 响应"}, "202": map[string]any{"description": "通知消息已接收"}},
				},
			},
		},
	}
	writeJSONWithETag(w, r, spec, "public, max-age=300", nil)
}

func parseQuestionFilterQuery(r *http.Request) (subID int64, qType, keyword string, invalid []InvalidParam) {
	qp := r.URL.Query()
	if rawSub := strings.TrimSpace(qp.Get("subject_id")); rawSub != "" {
		v, err := strconv.ParseInt(rawSub, 10, 64)
		if err != nil || v < 0 {
			invalid = append(invalid, InvalidParam{Name: "subject_id", Reason: "must be a non-negative integer"})
		} else {
			subID = v
		}
	}
	if rawType := strings.TrimSpace(qp.Get("q_type")); rawType != "" {
		up := strings.ToUpper(rawType)
		switch up {
		case model.QuestionTypeSingle, model.QuestionTypeMulti, model.QuestionTypeJudge:
			qType = up
		default:
			invalid = append(invalid, InvalidParam{Name: "q_type", Reason: "must be one of SINGLE, MULTI, JUDGE"})
		}
	}
	keyword = strings.TrimSpace(qp.Get("q"))
	return subID, qType, keyword, invalid
}

func parseBoundedInt(raw string, def, minVal, maxVal int) (int, bool, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, true, ""
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal || v > maxVal {
		return 0, false, fmt.Sprintf("must be an integer between %d and %d", minVal, maxVal)
	}
	return v, true, ""
}

func buildOffsetLinkHeader(u *url.URL, total, limit, offset int) string {
	var links []string
	if offset+limit < total {
		nextU := *u
		q := nextU.Query()
		q.Set("limit", strconv.Itoa(limit))
		q.Set("offset", strconv.Itoa(offset+limit))
		nextU.RawQuery = q.Encode()
		links = append(links, fmt.Sprintf(`<%s>; rel="next"`, nextU.String()))
	}
	if offset > 0 {
		prevOff := offset - limit
		if prevOff < 0 {
			prevOff = 0
		}
		prevU := *u
		q := prevU.Query()
		q.Set("limit", strconv.Itoa(limit))
		q.Set("offset", strconv.Itoa(prevOff))
		prevU.RawQuery = q.Encode()
		links = append(links, fmt.Sprintf(`<%s>; rel="prev"`, prevU.String()))
	}
	return strings.Join(links, ", ")
}

func buildPageLinkHeader(u *url.URL, page, pageSize, totalPages int) string {
	var links []string
	if page < totalPages {
		nextU := *u
		q := nextU.Query()
		q.Set("page", strconv.Itoa(page+1))
		q.Set("page_size", strconv.Itoa(pageSize))
		nextU.RawQuery = q.Encode()
		links = append(links, fmt.Sprintf(`<%s>; rel="next"`, nextU.String()))
	}
	if page > 1 && totalPages > 0 {
		prevU := *u
		q := prevU.Query()
		q.Set("page", strconv.Itoa(page-1))
		q.Set("page_size", strconv.Itoa(pageSize))
		prevU.RawQuery = q.Encode()
		links = append(links, fmt.Sprintf(`<%s>; rel="prev"`, prevU.String()))
	}
	return strings.Join(links, ", ")
}
