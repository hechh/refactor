package auth

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"platform-admin/framework/middleware"
	"platform-admin/framework/secure"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

var (
	ErrWeakPassword         = uerror.New(int32(pb.ErrorCode_ERROR_CODE_WEAK_PASSWORD), "密码不符合要求")
	ErrInvalidCredentials   = uerror.New(int32(pb.ErrorCode_ERROR_CODE_INVALID_CREDENTIALS), "用户名或密码无效")
	ErrInvalidUsername      = uerror.New(int32(pb.ErrorCode_ERROR_CODE_INVALID_USERNAME), "用户名格式无效")
	ErrRegistrationDisabled = uerror.New(int32(pb.ErrorCode_ERROR_CODE_REGISTRATION_DISABLED), "注册已关闭")
)

// ServiceConfig 定义账号校验、会话时长和用户名限流预算。
type ServiceConfig struct {
	RegistrationEnabled                                  bool
	UsernamePattern                                      string
	PasswordMin, PasswordMax, DisplayNameMax, BcryptCost int
	IdleTTL, AbsoluteTTL, RefreshTTL                     time.Duration
	UsernameLimit                                        *middleware.Limiter
	Now                                                  func() time.Time
}

// Credentials 携带认证成功结果，Cookie 密值只交给 HTTP 适配层。
type Credentials struct {
	AccessToken, SigningKey, SessionCookie, RefreshCookie string
	ExpiresIn                                             int64
	AbsoluteExpiresAt                                     time.Time
}

// ThrottledError 为 HTTP 适配器提供下次可尝试的等待时间。
type ThrottledError struct{ RetryAfter time.Duration }

func (e ThrottledError) Error() string { return "username rate limited" }
func (e ThrottledError) Unwrap() error { return middleware.ErrRateLimited }

// Service 实现注册、登录、刷新及本人会话操作。
type Service struct {
	store     Store
	tokens    *secure.AccessTokens
	cfg       ServiceConfig
	username  *regexp.Regexp
	dummyHash []byte
}

// NewService 在启动时准备与真实账户成本相同的 bcrypt 比对夹具。
func NewService(store Store, tokens *secure.AccessTokens, cfg ServiceConfig) (*Service, error) {
	if store == nil || tokens == nil || cfg.PasswordMin < 8 || cfg.PasswordMax < cfg.PasswordMin || cfg.PasswordMax > 72 ||
		cfg.IdleTTL <= 0 || cfg.AbsoluteTTL < cfg.IdleTTL || cfg.RefreshTTL < time.Second || cfg.RefreshTTL > cfg.AbsoluteTTL ||
		cfg.DisplayNameMax < 1 || cfg.BcryptCost < bcrypt.MinCost || cfg.BcryptCost > 14 {
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "认证依赖或配置无效")
	}
	pattern, err := regexp.Compile(cfg.UsernamePattern)
	if err != nil {
		return nil, uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "编译用户名规则：%w", err)
	}
	if cfg.UsernamePattern == "" {
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "用户名规则不能为空")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("no account credential"), cfg.BcryptCost)
	if err != nil {
		return nil, uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "初始化密码比对：%w", err)
	}
	return &Service{store: store, tokens: tokens, cfg: cfg, username: pattern, dummyHash: dummy}, nil
}

// Register 只创建用户，不创建会话或颁发令牌。
func (s *Service) Register(ctx context.Context, username, password, displayName string) (string, error) {
	username = strings.TrimSpace(username)
	if !s.validUsername(username) {
		return "", ErrInvalidUsername
	}
	if len(password) < s.cfg.PasswordMin || len(password) > s.cfg.PasswordMax {
		return "", ErrWeakPassword
	}
	if strings.ContainsFunc(displayName, unicode.IsControl) {
		return "", uerror.New(int32(pb.ErrorCode_ERROR_CODE_INVALID_REQUEST), "认证字段无效")
	}
	displayName = strings.TrimSpace(displayName)
	if !utf8.ValidString(displayName) || utf8.RuneCountInString(displayName) > s.cfg.DisplayNameMax {
		return "", uerror.New(int32(pb.ErrorCode_ERROR_CODE_INVALID_REQUEST), "认证字段无效")
	}
	if !s.cfg.RegistrationEnabled {
		return "", ErrRegistrationDisabled
	}
	if displayName == "" {
		displayName = username
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.cfg.BcryptCost)
	if err != nil {
		return "", uerror.Wrapf(int32(pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR), err)
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return "", uerror.Wrapf(int32(pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR), err)
	}
	now := uint64(s.cfg.Now().UnixMilli())
	user := &pb.UserModel{UserId: id.String(), Username: username, PasswordHash: string(hash), DisplayName: displayName,
		Status: pb.UserStatus_USER_STATUS_ACTIVE, CreatedAt: now, UpdatedAt: now, Version: 1}
	if err := s.store.CreateUser(ctx, user); err != nil {
		return "", err
	}
	return user.GetUserId(), nil
}

// Login 对不存在或停用的账号执行等价比对，成功后原子提交会话。
func (s *Service) Login(ctx context.Context, username, password string) (Credentials, error) {
	username = strings.TrimSpace(username)
	if s.cfg.UsernameLimit != nil {
		key := username
		if !s.validUsername(key) {
			key = ""
		}
		if ok, wait := s.cfg.UsernameLimit.Allow(key); !ok {
			return Credentials{}, ThrottledError{RetryAfter: wait}
		}
	}
	if !s.validUsername(username) {
		return Credentials{}, ErrInvalidUsername
	}
	if len(password) < 1 || len(password) > s.cfg.PasswordMax {
		return Credentials{}, uerror.New(int32(pb.ErrorCode_ERROR_CODE_INVALID_REQUEST), "认证字段无效")
	}
	user, err := s.store.FindUser(ctx, username)
	if err != nil && !errors.Is(err, ErrUserMissing) {
		return Credentials{}, err
	}
	active := user != nil && user.GetStatus() == pb.UserStatus_USER_STATUS_ACTIVE
	hash := s.dummyHash
	if active {
		hash = []byte(user.GetPasswordHash())
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil || !active {
		return Credentials{}, ErrInvalidCredentials
	}
	return s.createSession(ctx, user.GetUserId())
}

// Refresh 只在存储确认轮换后返回凭证，保持原会话和签名密钥。
func (s *Service) Refresh(ctx context.Context, id secure.Identity, value string) (Credentials, error) {
	oldHash, ok := providedHash(value)
	if !ok {
		return Credentials{}, ErrRefreshInvalid
	}
	next, nextHash, err := randomSecret()
	if err != nil {
		return Credentials{}, err
	}
	access, expires, err := s.tokens.Issue(id.Subject, id.SessionID)
	if err != nil {
		return Credentials{}, uerror.Wrapf(int32(pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR), err)
	}
	session, err := s.store.RotateRefresh(ctx, id.Subject, id.SessionID, oldHash, nextHash, s.cfg.RefreshTTL)
	if err != nil {
		return Credentials{}, err
	}
	return Credentials{AccessToken: access, SigningKey: encodeSecret(session.HMACKey), RefreshCookie: next,
		ExpiresIn: remaining(expires, s.cfg.Now()), AbsoluteExpiresAt: session.AbsoluteExpiresAt}, nil
}

// Logout 只终止调用方当前会话。
func (s *Service) Logout(ctx context.Context, id secure.Identity) error {
	return s.store.RevokeSession(ctx, id.Subject, id.SessionID)
}

// Me 查询通过准入的当前用户。
func (s *Service) Me(ctx context.Context, id secure.Identity) (*pb.UserModel, error) {
	user, err := s.store.GetUser(ctx, id.Subject)
	if errors.Is(err, ErrUserMissing) {
		return nil, secure.ErrSessionInvalid
	}
	return user, err
}

func (s *Service) validUsername(username string) bool {
	return len(username) >= 3 && len(username) <= 32 && s.username.MatchString(username)
}
