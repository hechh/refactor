package config

import "time"

// Config 保存启动期的配置快照；校验成功后才交给组合根。
type Config struct {
	Server    Server    `yaml:"server"`
	Security  Security  `yaml:"security"`
	Auth      Auth      `yaml:"auth"`
	RateLimit RateLimit `yaml:"rate_limit"`
	Logging   Logging   `yaml:"logging"`
	Trace     Trace     `yaml:"trace"`
}

// Server 给传输层提供监听、资源上限及显式信任的代理来源。
type Server struct {
	Addr              string        `yaml:"addr"`
	PublicOrigin      string        `yaml:"public_origin"`
	ReadHeaderTimeout time.Duration `yaml:"read_header_timeout"`
	ReadTimeout       time.Duration `yaml:"read_timeout"`
	WriteTimeout      time.Duration `yaml:"write_timeout"`
	IdleTimeout       time.Duration `yaml:"idle_timeout"`
	ShutdownTimeout   time.Duration `yaml:"shutdown_timeout"`
	MaxBodyBytes      int64         `yaml:"max_body_bytes"`
	TrustedProxies    []string      `yaml:"trusted_proxies"`
}

// Security 保存框架和会话实现分别使用的安全配置，不含请求状态。
type Security struct {
	JWT     JWT     `yaml:"jwt"`
	Session Session `yaml:"session"`
	Refresh Refresh `yaml:"refresh"`
	HMAC    HMAC    `yaml:"hmac"`
	Cookies Cookies `yaml:"cookies"`
	CSRF    CSRF    `yaml:"csrf"`
}

// JWT 描述单签名密钥配置；Key 不得写入日志或序列化输出。
type JWT struct {
	Issuer    string        `yaml:"issuer"`
	Audience  string        `yaml:"audience"`
	Algorithm string        `yaml:"algorithm"`
	Key       string        `yaml:"key" json:"-"`
	KeyID     string        `yaml:"key_id"`
	AccessTTL time.Duration `yaml:"access_ttl"`
	Leeway    time.Duration `yaml:"leeway"`
}

// Session 的空闲截止不得早于 access 截止，也不得超过绝对截止。
type Session struct {
	CookieName  string        `yaml:"cookie_name"`
	IdleTTL     time.Duration `yaml:"idle_ttl"`
	AbsoluteTTL time.Duration `yaml:"absolute_ttl"`
}

// Refresh 的 Cookie 仅发往刷新端点，服务端令牌期限受会话绝对截止约束。
type Refresh struct {
	CookieName string        `yaml:"cookie_name"`
	CookiePath string        `yaml:"cookie_path"`
	TTL        time.Duration `yaml:"ttl"`
}

// HMAC 的 nonce 占用期覆盖整个有效签名窗口及额外缓冲时间。
type HMAC struct {
	WindowPast   time.Duration `yaml:"window_past"`
	WindowFuture time.Duration `yaml:"window_future"`
	NonceTTL     time.Duration `yaml:"nonce_ttl"`
}

// Cookies 限定同源浏览器策略；非 Secure 配置只能供本地 HTTP 使用。
type Cookies struct {
	Secure          bool   `yaml:"secure"`
	SessionSameSite string `yaml:"session_same_site"`
	RefreshSameSite string `yaml:"refresh_same_site"`
}

// CSRF 定义浏览器必须显式发送、不能自动补齐的头部。
type CSRF struct {
	RequestHeader      string `yaml:"request_header"`
	RequestHeaderValue string `yaml:"request_header_value"`
}

// Auth 是启动期账号参数，具体校验在业务模块中执行。
type Auth struct {
	RegistrationEnabled  bool   `yaml:"registration_enabled"`
	PasswordMinLength    int    `yaml:"password_min_length"`
	PasswordMaxBytes     int    `yaml:"password_max_bytes"`
	UsernamePattern      string `yaml:"username_pattern"`
	DisplayNameMaxLength int    `yaml:"display_name_max_length"`
	BcryptCost           int    `yaml:"bcrypt_cost"`
}

// RateLimit 以配置值分开登录和注册预算，两者不共享计数。
type RateLimit struct {
	Login    LoginLimit    `yaml:"login"`
	Register RegisterLimit `yaml:"register"`
}

// LoginLimit 包含登录的来源及用户名两层预算。
type LoginLimit struct {
	PerIP       string `yaml:"per_ip"`
	PerUsername string `yaml:"per_username"`
}

// RegisterLimit 限定同一来源在注册窗口中的最大次数。
type RegisterLimit struct {
	PerIP string `yaml:"per_ip"`
}

// Logging 控制日志级别及输出格式，不参与业务裁决。
type Logging struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// Trace 控制是否从配置的头部提取链路标识。
type Trace struct {
	Enabled bool   `yaml:"enabled"`
	Header  string `yaml:"header"`
}
