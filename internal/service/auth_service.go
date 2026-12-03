package service

import (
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

const (
	sessionTTL        = 24 * time.Hour // Web 登录会话有效期
	saltRandomBytes   = 16             // 口令加密安全随机盐字节数
	sessionTokenBytes = 24             // 会话 Token 随机字节数
	apiTokenBytes     = 32             // MCP 访问令牌随机字节数
)

var (
	usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)

	// ErrInvalidCredentials 表示登录用户名不存在或口令错误。
	ErrInvalidCredentials = errors.New("用户名或口令不正确")
	// ErrInvalidInput 表示账号、口令或令牌格式不符合安全契约。
	ErrInvalidInput = errors.New("输入参数不合法")
)

// SessionInfo 保存服务端内存会话关联的用户身份与过期时间。
type SessionInfo struct {
	UserID    int64
	Username  string
	Role      string
	ExpiresAt time.Time
}

// SessionStore 基于读写锁管理在线用户的服务端内存会话映射。
type SessionStore struct {
	mu       sync.RWMutex
	sessions map[string]SessionInfo
}

// NewSessionStore 初始化空的服务端会话表。
func NewSessionStore() *SessionStore {
	return &SessionStore{sessions: make(map[string]SessionInfo)}
}

// Create 为指定用户签发随机会话 Token，有效期 24 小时。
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

// Get 校验并返回有效会话信息；若过期或不存在则清理并返回 false。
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

// Delete 主动注销并移除指定会话 Token。
func (s *SessionStore) Delete(token string) {
	if token == "" {
		return
	}
	s.mu.Lock()
	delete(s.sessions, token)
	s.mu.Unlock()
}

// AuthService 封装用户注册、加盐摘要校验、会话管理、冷启动及 MCP 令牌鉴权。
type AuthService struct {
	store    dao.Store
	sessions *SessionStore
}

// NewAuthService 创建认证业务服务实例。
func NewAuthService(store dao.Store, sessions *SessionStore) *AuthService {
	if sessions == nil {
		sessions = NewSessionStore()
	}
	return &AuthService{store: store, sessions: sessions}
}

// ValidateCredentials 按契约校验用户名正则及口令长度边界（6~64 字符且禁纯空白）。
func ValidateCredentials(username, password string) error {
	if !usernamePattern.MatchString(username) {
		return fmt.Errorf("%w: 用户名须为 3～32 位字母、数字或下划线", ErrInvalidInput)
	}
	if len(password) < 6 || len(password) > 64 || strings.TrimSpace(password) == "" {
		return fmt.Errorf("%w: 口令长度须为 6～64 个字符且不能为纯空白", ErrInvalidInput)
	}
	return nil
}

// HashPassword 生成 16 字节随机盐并计算 salt$sha256(salt:password) 存储摘要。
func HashPassword(password string) (string, error) {
	salt, err := randomHex(saltRandomBytes)
	if err != nil {
		return "", err
	}
	return hashWithSalt(salt, password), nil
}

// VerifyPassword 使用常量时间比较验证明文口令与数据库加盐摘要是否匹配。
func VerifyPassword(password, storedHash string) bool {
	parts := strings.SplitN(storedHash, "$", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	expected := hashWithSalt(parts[0], password)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(storedHash)) == 1
}

// RegisterStudent 公开注册入口，服务层固定以 student 角色入库防提权。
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

// Login 验证用户凭证并签发服务端会话 Token。
func (a *AuthService) Login(username, password string) (string, model.User, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return "", model.User{}, ErrInvalidCredentials
	}
	u, err := a.store.GetUserByUsername(username)
	if err != nil {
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

// Logout 删除服务端内存会话记录。
func (a *AuthService) Logout(token string) {
	a.sessions.Delete(token)
}

// GetUserFromSession 根据会话 Token 查询最新用户实体；无效时返回 nil。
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

// EnsureInitialAdmin 实现 release 模式无阻塞冷启动：
// 仅当库内管理员数为 0 时初始化管理员（绝不等待 stdin 交互）。
// 返回 created=true 时同时返回新建管理员账号与一次性口令供控制台打印。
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

// GenerateAPIToken 生成 32 字节随机十六进制个人 MCP 访问令牌，库内仅写入其 SHA-256 摘要。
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

// AuthenticateMCPToken 对 HTTP Bearer 明文令牌取 SHA-256 摘要并映射到所属用户。
func (a *AuthService) AuthenticateMCPToken(rawToken string) (model.User, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return model.User{}, dao.ErrNotFound
	}
	return a.store.GetUserByAPITokenHash(HashAPIToken(rawToken))
}

// HashAPIToken 计算 MCP 访问令牌的 SHA-256 十六进制摘要。
func HashAPIToken(rawToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	return hex.EncodeToString(sum[:])
}

func hashWithSalt(salt, password string) string {
	sum := sha256.Sum256([]byte(salt + ":" + password))
	return salt + "$" + hex.EncodeToString(sum[:])
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func randomPassword(length int) (string, error) {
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
