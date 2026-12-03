package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"online-quiz-wrongbook/internal/dao"
	"online-quiz-wrongbook/internal/model"
)

// ============================================================================
// M04（C07）：身份认证、加盐口令摘要、服务端内存会话与 MCP 令牌管理部件
// ============================================================================

const (
	// sessionTTL 定义浏览器会话 Cookie（quiz_session）的最长有效生命周期为 24 小时。
	sessionTTL = 24 * time.Hour
	// saltRandomBytes 定义用户注册或初始化时生成加密安全随机盐的字节长度（16B = 32 位 hex）。
	saltRandomBytes = 16
	// sessionTokenBytes 定义会话 Token 随机字节数，确保不可预测性。
	sessionTokenBytes = 24
	// apiTokenBytes 定义个人 MCP 访问令牌随机字节数（32B = 64 位 hex）。
	apiTokenBytes = 32
)

var (
	// usernamePattern 严格限制用户名仅由 3~32 位字母、数字或下划线组成。
	usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)

	// ErrInvalidCredentials 表示登录用户名不存在或口令摘要比对不通过。
	ErrInvalidCredentials = errors.New("用户名或口令不正确")
	// ErrInvalidInput 表示输入字段不符合格式、长度或枚举范围约束。
	ErrInvalidInput = errors.New("输入参数不合法")
)

// SessionInfo 保存服务端内存会话绑定的用户身份快照与过期时间戳。
type SessionInfo struct {
	UserID    int64     // 已登录用户主键
	Username  string    // 用户名快照
	Role      string    // 权限角色（student / admin）
	ExpiresAt time.Time // 会话绝对过期时间点
}

// SessionStore 基于读写锁 sync.RWMutex 实现线程安全的服务端内存会话表。
type SessionStore struct {
	mu       sync.RWMutex
	sessions map[string]SessionInfo
}

// NewSessionStore 初始化空的服务端内存会话管理器。
func NewSessionStore() *SessionStore {
	return &SessionStore{sessions: make(map[string]SessionInfo)}
}

// Create 为通过鉴权的用户生成随机高熵会话 Token 并登记 24 小时有效期。
func (s *SessionStore) Create(u model.User) (string, error) {
	tok, err := randomHex(sessionTokenBytes)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.sessions[tok] = SessionInfo{
		UserID:    u.ID,
		Username:  u.Username,
		Role:      u.Role,
		ExpiresAt: time.Now().Add(sessionTTL),
	}
	s.mu.Unlock()
	return tok, nil
}

// Get 根据请求 Cookie 携带的 Token 检索会话；若已过期则惰性回收并返回 false。
func (s *SessionStore) Get(token string) (SessionInfo, bool) {
	if token == "" {
		return SessionInfo{}, false
	}
	s.mu.RLock()
	info, ok := s.sessions[token]
	s.mu.RUnlock()
	if !ok {
		return SessionInfo{}, false
	}
	if time.Now().After(info.ExpiresAt) {
		s.Delete(token)
		return SessionInfo{}, false
	}
	return info, true
}

// Delete 在用户注销退出或凭证失效时立刻移除服务端会话条目。
func (s *SessionStore) Delete(token string) {
	if token == "" {
		return
	}
	s.mu.Lock()
	delete(s.sessions, token)
	s.mu.Unlock()
}

// PruneExpired 扫描并清理全部已过期的内存会话条目，返回本次清理数量。
func (s *SessionStore) PruneExpired() int {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for tok, info := range s.sessions {
		if now.After(info.ExpiresAt) {
			delete(s.sessions, tok)
			removed++
		}
	}
	return removed
}

// StartCleanup 启动后台定时清理协程，随 ctx 取消自动优雅退出，防止过期会话长期滞留内存。
func (s *SessionStore) StartCleanup(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.PruneExpired()
			}
		}
	}()
}

// AuthService 统一承载账号校验、加盐 SHA-256 摘要、冷启动初始化与 MCP 令牌签发鉴权。
type AuthService struct {
	store    dao.Store
	sessions *SessionStore
}

// NewAuthService 构造注入仓储接口与会话管理器的认证业务服务。
func NewAuthService(store dao.Store, sessions *SessionStore) *AuthService {
	if sessions == nil {
		sessions = NewSessionStore()
	}
	return &AuthService{store: store, sessions: sessions}
}

// ValidateCredentials 按系统安全边界契约校验用户名正则与口令长度（6~64 字符且禁纯空白）。
func ValidateCredentials(username, password string) error {
	if !usernamePattern.MatchString(username) {
		return fmt.Errorf("%w: 用户名须为 3～32 位字母、数字或下划线", ErrInvalidInput)
	}
	if len(password) < 6 || len(password) > 64 || strings.TrimSpace(password) == "" {
		return fmt.Errorf("%w: 口令长度须为 6～64 个字符且不能为纯空白", ErrInvalidInput)
	}
	return nil
}

// HashPassword 使用 crypto/rand 生成 16 字节随机盐并计算 salt$sha256(salt:password)。
func HashPassword(password string) (string, error) {
	salt, err := randomHex(saltRandomBytes)
	if err != nil {
		return "", err
	}
	return hashWithSalt(salt, password), nil
}

// VerifyPassword 采用常量时间比对（ConstantTimeCompare）校验明文口令与加盐摘要是否匹配，
// 防止时序侧信道泄露摘要特征。
func VerifyPassword(password, storedHash string) bool {
	parts := strings.SplitN(storedHash, "$", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	expected := hashWithSalt(parts[0], password)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(storedHash)) == 1
}

// RegisterStudent 为公开注册页提供账号创建服务，服务层硬编码授予 student 角色防止前端提权篡改。
func (a *AuthService) RegisterStudent(username, password string) (int64, error) {
	username = strings.TrimSpace(username)
	if err := ValidateCredentials(username, password); err != nil {
		return 0, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return 0, err
	}
	return a.store.CreateUser(username, hash, model.RoleStudent)
}

// Login 验证用户账号密码成功后签发会话 Token 并返回用户主体信息。
func (a *AuthService) Login(username, password string) (string, model.User, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return "", model.User{}, ErrInvalidCredentials
	}
	u, err := a.store.GetUserByUsername(username)
	if err != nil {
		// 对外统一提示“用户名或口令不正确”，避免枚举用户是否存在
		if errors.Is(err, dao.ErrNotFound) {
			return "", model.User{}, ErrInvalidCredentials
		}
		return "", model.User{}, err
	}
	if !VerifyPassword(password, u.PasswordHash) {
		return "", model.User{}, ErrInvalidCredentials
	}
	tok, err := a.sessions.Create(u)
	if err != nil {
		return "", model.User{}, err
	}
	return tok, u, nil
}

// Logout 删除对应会话 Token 使浏览器 Cookie 失效。
func (a *AuthService) Logout(token string) {
	a.sessions.Delete(token)
}

// GetUserFromSession 根据会话 Token 反查最新持久化用户信息，供页面与中间件鉴权使用。
func (a *AuthService) GetUserFromSession(token string) *model.User {
	info, ok := a.sessions.Get(token)
	if !ok {
		return nil
	}
	u, err := a.store.GetUserByID(info.UserID)
	if err != nil {
		a.sessions.Delete(token)
		return nil
	}
	return &u
}

// EnsureInitialAdmin 执行 release 模式无阻塞冷启动检查：
// 1. 仅当库内管理员人数 CountAdmins()==0 时触发初始化；
// 2. 若未指定 -init-admin，自动通过 crypto/rand 生成 12 位随机密码并一次性输出，绝不等待 stdin；
// 3. 若库内已存在管理员则立即跳过，保证多次重启幂等安全。
func (a *AuthService) EnsureInitialAdmin(initSpec string) (created bool, username, plainPassword string, err error) {
	cnt, err := a.store.CountAdmins()
	if err != nil {
		return false, "", "", err
	}
	if cnt > 0 {
		return false, "", "", nil
	}

	username = "admin"
	if strings.TrimSpace(initSpec) != "" {
		parts := strings.SplitN(initSpec, ":", 2)
		if len(parts) != 2 {
			return false, "", "", fmt.Errorf("%w: -init-admin 格式须为 <用户名>:<口令>", ErrInvalidInput)
		}
		username = strings.TrimSpace(parts[0])
		plainPassword = parts[1]
	} else {
		plainPassword, err = randomPassword(12)
		if err != nil {
			return false, "", "", err
		}
	}

	if err := ValidateCredentials(username, plainPassword); err != nil {
		return false, "", "", err
	}
	hash, err := HashPassword(plainPassword)
	if err != nil {
		return false, "", "", err
	}
	if _, err := a.store.CreateUser(username, hash, model.RoleAdmin); err != nil {
		return false, "", "", err
	}
	return true, username, plainPassword, nil
}

// GenerateAPIToken 生成或重置指定用户的 32 字节个人 MCP Bearer 访问令牌。
// 库内仅覆盖写入其 SHA-256 摘要，明文令牌仅通过本次调用返回值一次性展现。
func (a *AuthService) GenerateAPIToken(userID int64) (string, error) {
	rawToken, err := randomHex(apiTokenBytes)
	if err != nil {
		return "", err
	}
	if err := a.store.UpdateUserAPITokenHash(userID, HashAPIToken(rawToken)); err != nil {
		return "", err
	}
	return rawToken, nil
}

// AuthenticateMCPToken 对 HTTP Bearer 明文令牌取 SHA-256 哈希并解析出所属用户主体。
func (a *AuthService) AuthenticateMCPToken(rawToken string) (model.User, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return model.User{}, dao.ErrNotFound
	}
	return a.store.GetUserByAPITokenHash(HashAPIToken(rawToken))
}

// HashAPIToken 计算个人 MCP 访问令牌的 SHA-256 小写十六进制摘要。
func HashAPIToken(rawToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	return hex.EncodeToString(sum[:])
}

// hashWithSalt 按契约公式 salt$hex(sha256(salt + ":" + password)) 构造存储摘要。
func hashWithSalt(salt, password string) string {
	// 使用冒号分隔盐与口令原文，避免不同拼接组合产生前缀歧义碰撞
	sum := sha256.Sum256([]byte(salt + ":" + password))
	return salt + "$" + hex.EncodeToString(sum[:])
}

// randomHex 使用操作系统密码学安全伪随机数生成器读取 nBytes 字节并编码为十六进制串。
func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// randomPassword 为 release 模式冷启动自动生成高强度随机管理员初始口令。
func randomPassword(length int) (string, error) {
	// 避开易混淆字符（0/O、1/l/I），方便管理员抄录随机初始化口令
	const charset = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#%"
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	for i := range buf {
		buf[i] = charset[int(buf[i])%len(charset)]
	}
	return string(buf), nil
}
