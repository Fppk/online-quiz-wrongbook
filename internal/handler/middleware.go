package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

// ============================================================================
// M05（HTTP 标准中间件管线）：
//   1. Recover 异常捕获 + RFC 9457 / HTML 500 兜底
//   2. X-Request-Id 全链路请求追踪（透传至 context 与日志）
//   3. slog 结构化 HTTP 访问日志
//   4. OWASP Secure Headers + 严格零内联 Content-Security-Policy
//   5. Go 1.25+ http.CrossOriginProtection 原生跨站写请求（CSRF）防护
// ============================================================================

type ctxKey int

const requestIDContextKey ctxKey = 0

// RequestIDFromContext 从请求上下文读取当前请求的关联追踪 ID。
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(requestIDContextKey).(string); ok {
		return v
	}
	return ""
}

// chainMiddlewares 按由外到内顺序装配标准 HTTP 中间件管线。
func (h *Handler) chainMiddlewares(next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	// /mcp 面向外部 AI 客户端提供 Bearer 令牌鉴权 POST 接口，按规范放行非浏览器跨源调用
	cop.AddInsecureBypassPattern("/mcp")
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeProblem(w, r, http.StatusForbidden, "csrf-rejected", "跨站写请求已被原生同源防护策略拦截")
			return
		}
		h.renderErrorPage(w, r, http.StatusForbidden, "跨站请求被拦截 (403)", "出于安全考虑，系统拒绝了来自外部站点的表单提交请求，请从本站页面重新操作。")
	}))

	wrapped := cop.Handler(next)
	wrapped = h.securityHeadersMiddleware(wrapped)
	wrapped = h.accessLogMiddleware(wrapped)
	wrapped = requestIDMiddleware(wrapped)
	wrapped = h.recoverMiddleware(wrapped)
	return wrapped
}

// recoverMiddleware 捕获处理链中任何未预期 panic，防止单请求崩溃拖垮整进程。
func (h *Handler) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				h.log().Error("http handler panic recovered",
					slog.String("request_id", RequestIDFromContext(r.Context())),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.Any("panic", rec),
					slog.String("stack", string(debug.Stack())),
				)
				if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp" {
					writeProblem(w, r, http.StatusInternalServerError, "internal-error", "服务器内部发生意外错误")
					return
				}
				http.Error(w, "服务器内部错误 (500)", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// requestIDMiddleware 提取或签发合法的 X-Request-Id，写入 Context 与响应头。
func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := sanitizeRequestID(r.Header.Get("X-Request-Id"))
		if rid == "" {
			rid = newRequestID()
		}
		ctx := context.WithValue(r.Context(), requestIDContextKey, rid)
		w.Header().Set("X-Request-Id", rid)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// statusRecorder 包装 http.ResponseWriter 以精确捕获响应状态码与写入字节数。
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (sr *statusRecorder) WriteHeader(code int) {
	if sr.status == 0 {
		sr.status = code
		sr.ResponseWriter.WriteHeader(code)
	}
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	if sr.status == 0 {
		sr.status = http.StatusOK
	}
	n, err := sr.ResponseWriter.Write(p)
	sr.bytes += n
	return n, err
}

// Unwrap 保留标准库 http.ResponseController 访问底层 Writer 的能力。
func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

// accessLogMiddleware 使用 Go 标准库 slog 记录结构化请求审计日志。
func (h *Handler) accessLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sr := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(sr, r)
		if sr.status == 0 {
			sr.status = http.StatusOK
		}
		// 静态资源高频成功请求在 Release 下不刷屏，仅非 2xx/3xx 或业务路由记录 Info
		if strings.HasPrefix(r.URL.Path, "/static/") && sr.status < 400 {
			return
		}
		h.log().Info("http request",
			slog.String("request_id", RequestIDFromContext(r.Context())),
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", sr.status),
			slog.Int("bytes", sr.bytes),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
		)
	})
}

// securityHeadersMiddleware 按 OWASP Secure Headers Project 注入严格安全响应头。
func (h *Handler) securityHeadersMiddleware(next http.Handler) http.Handler {
	const cspPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := w.Header()
		hdr.Set("X-Content-Type-Options", "nosniff")
		hdr.Set("X-Frame-Options", "DENY")
		hdr.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		hdr.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		hdr.Set("Content-Security-Policy", cspPolicy)

		if isPrivateCachePath(r.URL.Path) || r.Method != http.MethodGet {
			hdr.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func isPrivateCachePath(path string) bool {
	switch path {
	case "/wrong-book", "/stats", "/admin", "/login", "/register", "/logout", "/practice/submit", "/stats/token":
		return true
	}
	return strings.HasPrefix(path, "/wrong-book/") || strings.HasPrefix(path, "/admin/")
}

func sanitizeRequestID(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 64 {
		return ""
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return ""
		}
	}
	return raw
}

func newRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req-fallback"
	}
	return hex.EncodeToString(b[:])
}
