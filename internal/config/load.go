package config

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"platform-admin/pkg/uerror"
)

const (
	_REFRESH_PATH   = "/api/v1/auth/refresh"
	_MAX_BODY_BYTES = 10 << 20
	_MAX_CLOCK_SKEW = 30 * time.Second
)

// Load 只接收单文档 YAML，并在返回前完成环境变量与跨字段校验。
func Load(ctx context.Context, path string) (*Config, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "打开配置: %w", err)
	}
	cfg, decodeErr := decode(file)
	if err := errors.Join(decodeErr, file.Close()); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cfg.validate(os.Getenv("ADMIN_ENV")); err != nil {
		return nil, err
	}
	return cfg, nil
}

// decode 避免将解析器可能包含密钥的原始值复制到启动日志。
func decode(reader io.Reader) (*Config, error) {
	decoder := yaml.NewDecoder(reader)
	decoder.KnownFields(true)
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		var typeErr *yaml.TypeError
		if errors.As(err, &typeErr) {
			const prefix = "field "
			for _, detail := range typeErr.Errors {
				_, field, found := strings.Cut(detail, prefix)
				if name, _, ok := strings.Cut(field, " not found in type "); found && ok {
					return nil, uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "未知配置字段 %q", name)
				}
			}
		}
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "YAML 配置无效，检查字段类型和重复键")
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "配置仅允许一个 YAML 文档")
	}
	if cfg.Security.JWT.Key != "${ADMIN_JWT_KEY}" {
		// 配置文件不承载密钥，也不得在错误中回显该字段的内容。
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.jwt.key 必须引用 ADMIN_JWT_KEY")
	}
	cfg.Security.JWT.Key = os.Getenv("ADMIN_JWT_KEY")
	return &cfg, nil
}

// validate 按配置分组判定，错误只定位字段，不带配置值。
func (c *Config) validate(environment string) error {
	// 环境来自进程启动配置而不是 YAML；缺省按生产规则检查。
	if environment == "" {
		environment = "release"
	}
	if !oneOf(environment, "local", "test", "develop", "release") {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "ADMIN_ENV 不是受支持的运行环境")
	}
	if oneOf(environment, "develop", "release") && !c.Security.Cookies.Secure {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "部署环境要求 security.cookies.secure 为 true")
	}
	if environment == "release" && c.Auth.RegistrationEnabled {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "release 环境不得启用 auth.registration_enabled")
	}
	if err := c.Server.validate(c.Security.Cookies.Secure); err != nil {
		return err
	}
	if err := c.Security.validate(); err != nil {
		return err
	}
	if err := c.Auth.validate(); err != nil {
		return err
	}
	for _, limit := range []string{c.RateLimit.Login.PerIP, c.RateLimit.Login.PerUsername, c.RateLimit.Register.PerIP} {
		if _, _, err := ParseRate(limit); err != nil {
			return err
		}
	}
	if !oneOf(c.Logging.Level, "debug", "info", "warn", "error") || !oneOf(c.Logging.Format, "json", "text") {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "logging.level 或 logging.format 不受支持")
	}
	if strings.TrimSpace(c.Trace.Header) == "" {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "trace.header 不能为空")
	}
	return nil
}

// validate 只信任语法合法的监听地址与代理 CIDR，不在启动前做 DNS 查询。
func (s Server) validate(secure bool) error {
	_, rawPort, err := net.SplitHostPort(s.Addr)
	port, portErr := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || portErr != nil || port == 0 && rawPort != "0" {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "server.addr 必须是 host:port")
	}
	origin, err := url.Parse(s.PublicOrigin)
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.Path != "" ||
		origin.ForceQuery || origin.RawQuery != "" || strings.Contains(s.PublicOrigin, "#") ||
		!oneOf(origin.Scheme, "http", "https") || secure && origin.Scheme != "https" {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "server.public_origin 必须是对应环境的纯 HTTP(S) 源")
	}
	if s.ReadHeaderTimeout <= 0 || s.ReadHeaderTimeout > s.ReadTimeout || s.WriteTimeout <= 0 ||
		s.IdleTimeout <= 0 || s.ShutdownTimeout <= 0 {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "server HTTP 超时必须为正，且读头超时不得大于读超时")
	}
	if s.MaxBodyBytes < 1 || s.MaxBodyBytes > _MAX_BODY_BYTES {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "server.max_body_bytes 必须在 1 字节与 10 MiB 之间")
	}
	for _, proxy := range s.TrustedProxies {
		if _, _, err := net.ParseCIDR(proxy); err != nil {
			return uerror.New(uerror.INTERNAL_FAILURE_CODE, "server.trusted_proxies 必须为 CIDR 列表")
		}
	}
	return nil
}

// validate 在服务器启动前拒绝不能落地的令牌时间窗和 Cookie 配置。
func (s Security) validate() error {
	if s.JWT.Algorithm != "HS256" || len(s.JWT.Key) < 32 || strings.TrimSpace(s.JWT.Issuer) == "" ||
		strings.TrimSpace(s.JWT.Audience) == "" || strings.TrimSpace(s.JWT.KeyID) == "" {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.jwt 需要 HS256、至少 32 字节的密钥以及非空声明配置")
	}
	if s.JWT.AccessTTL <= 0 || s.JWT.AccessTTL >= s.Session.IdleTTL || s.Session.IdleTTL > s.Session.AbsoluteTTL {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.jwt.access_ttl 必须为正且小于 idle_ttl，idle_ttl 不得超过 absolute_ttl")
	}
	if s.JWT.Leeway < 0 || s.JWT.Leeway > _MAX_CLOCK_SKEW || s.Refresh.TTL <= 0 || s.Refresh.TTL > s.Session.AbsoluteTTL {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "JWT leeway 或 refresh TTL 超出范围")
	}
	// 使用减法比较时间窗，避免超大配置在加法中溢出后绕过校验。
	if s.HMAC.WindowPast <= 0 || s.HMAC.WindowFuture < 0 || s.HMAC.NonceTTL < 30*time.Second ||
		s.HMAC.WindowPast > s.HMAC.NonceTTL-30*time.Second ||
		s.HMAC.WindowFuture > s.HMAC.NonceTTL-30*time.Second-s.HMAC.WindowPast {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.hmac.nonce_ttl 必须覆盖完整签名窗口并多保留 30 秒")
	}
	if err := s.validateCookies(); err != nil {
		return err
	}
	header := strings.ToLower(s.CSRF.RequestHeader)
	if !strings.HasPrefix(header, "x-") || http.CanonicalHeaderKey(header) == header ||
		oneOf(header, "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto", "x-real-ip") ||
		strings.TrimSpace(s.CSRF.RequestHeaderValue) == "" || strings.ContainsAny(s.CSRF.RequestHeaderValue, "\r\n") {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.csrf 必须使用安全且非空的自定义头和值")
	}
	return nil
}

// validateCookies 防止浏览器因前缀、Path 或安全属性组合而拒收凭证。
func (s Security) validateCookies() error {
	if s.Refresh.CookiePath != _REFRESH_PATH {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.refresh.cookie_path 必须等于刷新端点")
	}
	if s.Session.CookieName == s.Refresh.CookieName {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.cookie_name 不得重复")
	}
	for _, name := range []string{s.Session.CookieName, s.Refresh.CookieName} {
		if err := (&http.Cookie{Name: name}).Valid(); err != nil {
			return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.cookie_name 非法")
		}
		if !s.Cookies.Secure && (strings.HasPrefix(name, "__Host-") || strings.HasPrefix(name, "__Secure-")) {
			return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.cookie_name 安全前缀要求 Secure")
		}
	}
	if s.Cookies.Secure && (s.Session.CookieName != "__Host-admin_session" ||
		s.Refresh.CookieName != "__Secure-admin_refresh") {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.cookie_name 必须为 __Host-admin_session 和 __Secure-admin_refresh")
	}
	if !oneOf(s.Cookies.SessionSameSite, "Lax", "Strict") || !oneOf(s.Cookies.RefreshSameSite, "Lax", "Strict") ||
		s.Cookies.Secure && s.Cookies.RefreshSameSite != "Strict" {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "security.cookies SameSite 配置不受支持")
	}
	return nil
}

// validate 约束账号配置；不让环境参数放宽 bcrypt 密码边界。
func (a Auth) validate() error {
	if a.PasswordMinLength < 8 || a.PasswordMaxBytes < a.PasswordMinLength || a.PasswordMaxBytes > 72 {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "auth.password_max_bytes 与 password_min_length 必须在 8 至 72 字节内")
	}
	if _, err := regexp.Compile(a.UsernamePattern); err != nil || a.UsernamePattern == "" {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "auth.username_pattern 不是有效的正则")
	}
	if a.DisplayNameMaxLength < 1 || a.DisplayNameMaxLength > 128 || a.BcryptCost < 10 || a.BcryptCost > 14 {
		return uerror.New(uerror.INTERNAL_FAILURE_CODE, "auth.display_name_max_length 或 auth.bcrypt_cost 超出范围")
	}
	return nil
}

// ParseRate 把正整数预算及 s/m/h 窗口转换成限流器可用的取值。
func ParseRate(raw string) (int, time.Duration, error) {
	count, unit, ok := strings.Cut(raw, "/")
	n, err := strconv.Atoi(count)
	if !ok || err != nil || n <= 0 || count != strconv.Itoa(n) {
		return 0, 0, uerror.New(uerror.INTERNAL_FAILURE_CODE, "rate_limit 必须是正整数与 s/m/h 窗口")
	}
	switch unit {
	case "s":
		return n, time.Second, nil
	case "m":
		return n, time.Minute, nil
	case "h":
		return n, time.Hour, nil
	default:
		return 0, 0, uerror.New(uerror.INTERNAL_FAILURE_CODE, "rate_limit 窗口只支持 s/m/h")
	}
}

func oneOf(value string, choices ...string) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}
