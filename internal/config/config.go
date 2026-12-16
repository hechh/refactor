// Package config 在装配前加载并校验公共运行配置。
//
// YAML 由 Viper 读取并叠加 ADMIN_BACKEND_ 前缀的环境变量；可省项在加载时归一化。
// 业务模块私有片段只以原始映射保存在 Config.Admin，由模块自行解析，公共配置不引用业务模块。
package config

import (
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/viper"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const (
	_ENV_PREFIX         = "ADMIN_BACKEND"
	_SECRET_ENV_PREFIX  = "env:"
	_SECRET_FILE_PREFIX = "file:"
)

// SecretRef 是敏感配置的引用，格式为 env:<环境变量名> 或 file:<文件路径>，禁止写入明文。
type SecretRef string

// Config 是公共加载层归一化后的运行配置；admin 私有片段由 Admin 原样传递。
type Config struct {
	HTTP    HTTPConfig     `mapstructure:"http"`    // HTTP/TLS、容量与停机参数
	BFF     BFFConfig      `mapstructure:"bff"`     // BFF 保护参数与密钥引用
	MySQL   MySQLConfig    `mapstructure:"mysql"`   // MySQL 连接与连接池参数
	Redis   RedisConfig    `mapstructure:"redis"`   // 单分片 Redis 连接参数
	Session SessionConfig  `mapstructure:"session"` // 会话重试结果的独立保护密钥
	Runtime RuntimeConfig  `mapstructure:"runtime"` // Q-10 注入的进程、复核与安全恢复运行参数
	Admin   map[string]any `mapstructure:"admin"`   // admin 模块私有配置片段
}

// HTTPConfig 是 HTTPS 接入、请求处理时限与容量上限配置。
type HTTPConfig struct {
	ListenAddr         string          `mapstructure:"listen_addr"`          // 受限 BFF 入口监听地址，格式为 host:port
	CallbackListenAddr string          `mapstructure:"callback_listen_addr"` // 飞书独立回调 HTTPS 监听地址，格式为 host:port
	FeishuCallbackPath string          `mapstructure:"feishu_callback_path"` // 飞书独立回调的精确路径，必须以 / 开头
	TLS                TLSConfig       `mapstructure:"tls"`                  // 服务端 HTTPS 证书文件
	ReadHeaderTimeout  time.Duration   `mapstructure:"read_header_timeout"`  // 读取请求头超时，必须大于 0
	ReadTimeout        time.Duration   `mapstructure:"read_timeout"`         // 读取整个请求超时，必须大于 0
	WriteTimeout       time.Duration   `mapstructure:"write_timeout"`        // 写响应超时，必须大于 0
	IdleTimeout        time.Duration   `mapstructure:"idle_timeout"`         // 空闲连接超时，必须大于 0
	ShutdownTimeout    time.Duration   `mapstructure:"shutdown_timeout"`     // 停机排空预算，必须大于 0
	MaxHeaderBytes     int             `mapstructure:"max_header_bytes"`     // 请求头字节上限，必须大于 0
	MaxBodyBytes       int64           `mapstructure:"max_body_bytes"`       // 解密前请求体字节上限，必须大于 0
	MaxResponseBytes   int64           `mapstructure:"max_response_bytes"`   // 响应字节上限，必须大于 0
	RateLimit          RateLimitConfig `mapstructure:"rate_limit"`           // 请求限流窗口
}

// TLSConfig 保存服务端 HTTPS 证书与私钥文件路径。
type TLSConfig struct {
	CertFile string `mapstructure:"cert_file"` // 服务端证书 PEM 文件路径，必须非空
	KeyFile  string `mapstructure:"key_file"`  // 服务端私钥 PEM 文件路径，必须非空
}

// RateLimitConfig 定义固定窗口限流参数。
type RateLimitConfig struct {
	Requests int           `mapstructure:"requests"` // 窗口内允许的请求数，必须大于 0
	Window   time.Duration `mapstructure:"window"`   // 限流窗口时长，必须大于 0
}

// BFFConfig 是 BFF 请求保护、密钥轮换引用与可选双向 TLS 配置。
type BFFConfig struct {
	TimeWindow               time.Duration `mapstructure:"time_window"`                 // 请求时间戳有效窗，必须大于 0
	NonceRetention           time.Duration `mapstructure:"nonce_retention"`             // Nonce 保留时长，必须大于 0
	EncryptionKeyRef         SecretRef     `mapstructure:"encryption_key_ref"`          // AES-256-GCM 密钥引用
	SignatureKeyRef          SecretRef     `mapstructure:"signature_key_ref"`           // HMAC-SHA256 密钥引用
	PreviousEncryptionKeyRef SecretRef     `mapstructure:"previous_encryption_key_ref"` // 轮换旧加密密钥引用，可省
	PreviousSignatureKeyRef  SecretRef     `mapstructure:"previous_signature_key_ref"`  // 轮换旧签名密钥引用，可省
	EncryptionKeyID          string        `mapstructure:"encryption_key_id"`           // 活跃加密密钥标识，必须非空
	SigningKeyID             string        `mapstructure:"signing_key_id"`              // 活跃签名密钥标识，必须非空
	PreviousEncryptionKeyID  string        `mapstructure:"previous_encryption_key_id"`  // 上一代加密密钥标识，可省
	PreviousSigningKeyID     string        `mapstructure:"previous_signing_key_id"`     // 上一代签名密钥标识，可省
	MTLS                     MTLSConfig    `mapstructure:"mtls"`                        // 可选 BFF 双向 TLS 要求
}

// MTLSConfig 保存 BFF 客户端证书校验要求；只有具备成熟证书运维能力时才应置 Required。
type MTLSConfig struct {
	Required     bool   `mapstructure:"required"`       // 是否强制校验 BFF 客户端证书，可省，缺省 false
	ClientCAFile string `mapstructure:"client_ca_file"` // 客户端 CA 文件；Required 为 true 时必须非空
}

// MySQLConfig 是 MySQL 连接与连接池参数；凭据只通过 DSNRef 引用。
type MySQLConfig struct {
	Name            string        `mapstructure:"name"`               // 连接池注册名，必须非空
	DSNRef          SecretRef     `mapstructure:"dsn_ref"`            // 含凭据 DSN 的引用
	Timeout         time.Duration `mapstructure:"timeout"`            // 连接探测超时，可省，0 使用适配器默认值
	MaxOpenConns    int           `mapstructure:"max_open_conns"`     // 最大打开连接数，可省，0 表示不限制
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`     // 最大空闲连接数，可省，0 使用驱动默认值
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`  // 连接最长存活时间，可省，0 不按寿命回收
	ConnMaxIdleTime time.Duration `mapstructure:"conn_max_idle_time"` // 连接最长空闲时间，可省，0 不按空闲回收
}

// RedisConfig 是单分片统一写端 Redis 连接参数；密码只通过 PasswordRef 引用。
type RedisConfig struct {
	Name        string        `mapstructure:"name"`         // 连接池注册名，必须非空
	Addr        string        `mapstructure:"addr"`         // 写端地址，格式为 host:port
	Username    string        `mapstructure:"username"`     // 认证用户名，可省
	PasswordRef SecretRef     `mapstructure:"password_ref"` // 认证密码引用，可省，为空表示无密码
	DB          int           `mapstructure:"db"`           // 逻辑数据库编号，必须不小于 0
	Timeout     time.Duration `mapstructure:"timeout"`      // 单次网络超时，可省，0 使用适配器默认值
}

// SessionConfig 是会话刷新重试结果的独立服务端保护密钥配置。
type SessionConfig struct {
	ProtectionKeyID  string    `mapstructure:"protection_key_id"`  // 保护密钥标识，必须非空且不超过 128 字符
	ProtectionKeyRef SecretRef `mapstructure:"protection_key_ref"` // 保护密钥引用，必须为 env: 或 file: 引用
}

// RuntimeConfig 是 Q-10 显式注入的进程运行参数；本层不提供生产默认值。
type RuntimeConfig struct {
	InstanceID string                `mapstructure:"instance_id"` // 当前实例稳定标识，用于复核租约持有者
	Review     ReviewRuntimeConfig   `mapstructure:"review"`      // 复核循环运行参数
	Security   SecurityRuntimeConfig `mapstructure:"security"`    // 安全恢复评估参数与主体集合
}

// ReviewRuntimeConfig 是复核循环的租约、到期、落库预留与轮询参数。
type ReviewRuntimeConfig struct {
	LeaseDuration     time.Duration `mapstructure:"lease_duration"`     // 工作项租约有效期，必须长于单批预算
	DueAfter          time.Duration `mapstructure:"due_after"`          // 最近成功核验后再次复核的间隔
	PersistenceBudget time.Duration `mapstructure:"persistence_budget"` // 单员工落库与锁等待预留时间
	Interval          time.Duration `mapstructure:"interval"`           // 无立即续跑积压时的下一轮等待间隔
}

// SecurityRuntimeConfig 是安全恢复评估周期与完整写端/实例主体集合。
type SecurityRuntimeConfig struct {
	RecoveryInterval time.Duration `mapstructure:"recovery_interval"` // 恢复评估轮询间隔，必须大于 0
	WriterID         string        `mapstructure:"writer_id"`         // 统一写端稳定标识
	InstanceIDs      []string      `mapstructure:"instance_ids"`      // 仍可接流量的 Gin 实例完整标识集合
}

// Load 读取指定 YAML 文件，叠加 ADMIN_BACKEND_ 前缀环境变量，归一化并校验配置。
// 失败时返回带 UNKNOWN 诊断码且不含配置值的错误；返回的 Config 已通过 Validate。
func Load(path string) (*Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, configError("配置文件路径不能为空")
	}
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")
	v.SetEnvPrefix(_ENV_PREFIX)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	registerDefaults(v)
	if err := v.ReadInConfig(); err != nil {
		return nil, uerror.Errorf(packet.ErrorCode_UNKNOWN, "读取配置文件失败: %w", err)
	}
	if err := rejectUnknownKeys(v); err != nil {
		return nil, err
	}
	cfg, err := decodeConfig(v)
	if err != nil {
		return nil, err
	}
	normalizeConfig(cfg)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate 校验已归一化的 Config；它不补默认值，直接构造的配置也必须满足同一归一化约束。
// 错误只指出字段路径与原因，不包含配置值，并统一使用 UNKNOWN 诊断码。
func (c *Config) Validate() error {
	if c == nil {
		return configError("配置对象为空")
	}
	if err := c.HTTP.validate(); err != nil {
		return err
	}
	if err := c.BFF.validate(); err != nil {
		return err
	}
	if err := c.MySQL.validate(); err != nil {
		return err
	}
	if err := c.Redis.validate(); err != nil {
		return err
	}
	if err := c.Session.validate(); err != nil {
		return err
	}
	if err := validateOptionalRuntime(c.Runtime); err != nil {
		return err
	}
	if len(c.Admin) == 0 {
		return configError("admin 片段缺失")
	}
	return nil
}

// ValidateRuntime 校验组合根必需的 Q-10 显式运行参数与独立入口参数。
// 这些字段没有默认值：配置加载层为兼容旧样例允许省略，但 Build 前必须通过本校验。
func (c *Config) ValidateRuntime() error {
	if c == nil {
		return configError("配置对象为空")
	}
	if err := validateRuntimeConfig(c.Runtime); err != nil {
		return err
	}
	if c.HTTP.CallbackListenAddr == "" {
		return configError("http.callback_listen_addr 不能为空")
	}
	if err := c.HTTP.validateCallback(); err != nil {
		return err
	}
	if c.HTTP.FeishuCallbackPath == "" {
		return configError("http.feishu_callback_path 不能为空")
	}
	if c.BFF.SigningKeyID == "" {
		return configError("bff.signing_key_id 不能为空")
	}
	if c.BFF.EncryptionKeyID == "" {
		return configError("bff.encryption_key_id 不能为空")
	}
	if c.BFF.PreviousSignatureKeyRef != "" && c.BFF.PreviousSigningKeyID == "" {
		return configError("bff.previous_signing_key_id 不能为空")
	}
	if c.BFF.PreviousEncryptionKeyRef != "" && c.BFF.PreviousEncryptionKeyID == "" {
		return configError("bff.previous_encryption_key_id 不能为空")
	}
	if c.Session.ProtectionKeyID == "" {
		return configError("session.protection_key_id 不能为空")
	}
	if c.Session.ProtectionKeyRef == "" {
		return configError("session.protection_key_ref 不能为空")
	}
	return nil
}

// knownDefaults 返回全部公共配置键及其加载期归一化值。
// 必填键只登记零值以接收环境注入，零值仍会被 Validate 拒绝，不构成可用默认配置。
func knownDefaults() map[string]any {
	return map[string]any{
		"http.listen_addr":                   "",
		"http.callback_listen_addr":          "",
		"http.feishu_callback_path":          "",
		"http.tls.cert_file":                 "",
		"http.tls.key_file":                  "",
		"http.read_header_timeout":           time.Duration(0),
		"http.read_timeout":                  time.Duration(0),
		"http.write_timeout":                 time.Duration(0),
		"http.idle_timeout":                  time.Duration(0),
		"http.shutdown_timeout":              time.Duration(0),
		"http.max_header_bytes":              0,
		"http.max_body_bytes":                int64(0),
		"http.max_response_bytes":            int64(0),
		"http.rate_limit.requests":           0,
		"http.rate_limit.window":             time.Duration(0),
		"bff.time_window":                    time.Duration(0),
		"bff.nonce_retention":                time.Duration(0),
		"bff.encryption_key_ref":             "",
		"bff.signature_key_ref":              "",
		"bff.previous_encryption_key_ref":    "",
		"bff.previous_signature_key_ref":     "",
		"bff.encryption_key_id":              "",
		"bff.signing_key_id":                 "",
		"bff.previous_encryption_key_id":     "",
		"bff.previous_signing_key_id":        "",
		"bff.mtls.required":                  false,
		"bff.mtls.client_ca_file":            "",
		"mysql.name":                         "",
		"mysql.dsn_ref":                      "",
		"mysql.timeout":                      time.Duration(0),
		"mysql.max_open_conns":               0,
		"mysql.max_idle_conns":               0,
		"mysql.conn_max_lifetime":            time.Duration(0),
		"mysql.conn_max_idle_time":           time.Duration(0),
		"redis.name":                         "",
		"redis.addr":                         "",
		"redis.username":                     "",
		"redis.password_ref":                 "",
		"redis.db":                           0,
		"redis.timeout":                      time.Duration(0),
		"session.protection_key_id":          "",
		"session.protection_key_ref":         "",
		"runtime.instance_id":                "",
		"runtime.review.lease_duration":      time.Duration(0),
		"runtime.review.due_after":           time.Duration(0),
		"runtime.review.persistence_budget":  time.Duration(0),
		"runtime.review.interval":            time.Duration(0),
		"runtime.security.recovery_interval": time.Duration(0),
		"runtime.security.writer_id":         "",
		"runtime.security.instance_ids":      []string{},
	}
}

func registerDefaults(v *viper.Viper) {
	for key, value := range knownDefaults() {
		v.SetDefault(key, value)
	}
}

func rejectUnknownKeys(v *viper.Viper) error {
	known := knownDefaults()
	for _, key := range v.AllKeys() {
		if key == "admin" || strings.HasPrefix(key, "admin.") {
			continue
		}
		if _, ok := known[key]; !ok {
			return configError("未知配置项 %s", key)
		}
	}
	return nil
}

type configReader struct {
	v   *viper.Viper
	err error
}

func (r *configReader) text(key string) string {
	if r.err != nil {
		return ""
	}
	value := r.v.Get(key)
	if value == nil {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		r.err = configError("%s 必须为字符串", key)
		return ""
	}
	return text
}

// duration 读取并解析时长字符串；错误消息只保留字段路径，不回显原始值。
func (r *configReader) duration(key string) time.Duration {
	if r.err != nil {
		return 0
	}
	switch typed := r.v.Get(key).(type) {
	case time.Duration:
		return typed
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return 0
		}
		value, err := time.ParseDuration(text)
		if err != nil {
			r.err = configError("%s 必须为合法时长", key)
			return 0
		}
		return value
	default:
		r.err = configError("%s 必须为合法时长", key)
		return 0
	}
}

func (r *configReader) number(key string) int {
	if r.err != nil {
		return 0
	}
	value, ok := toInt64(r.v.Get(key))
	if !ok || int64(int(value)) != value {
		r.err = configError("%s 必须为整数", key)
		return 0
	}
	return int(value)
}

func (r *configReader) number64(key string) int64 {
	if r.err != nil {
		return 0
	}
	value, ok := toInt64(r.v.Get(key))
	if !ok {
		r.err = configError("%s 必须为整数", key)
		return 0
	}
	return value
}

func (r *configReader) boolean(key string) bool {
	if r.err != nil {
		return false
	}
	switch typed := r.v.Get(key).(type) {
	case bool:
		return typed
	case string:
		value, err := strconv.ParseBool(strings.TrimSpace(typed))
		if err == nil {
			return value
		}
	}
	r.err = configError("%s 必须为布尔值", key)
	return false
}

// stringList 读取字符串列表；YAML 列表与逗号分隔的环境变量覆盖都按同一规则解析。
func (r *configReader) stringList(key string) []string {
	if r.err != nil {
		return nil
	}
	value := r.v.Get(key)
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		return append([]string(nil), typed...)
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				r.err = configError("%s 必须为字符串列表", key)
				return nil
			}
			items = append(items, text)
		}
		return items
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return nil
		}
		parts := strings.Split(trimmed, ",")
		for index := range parts {
			parts[index] = strings.TrimSpace(parts[index])
		}
		return parts
	default:
		r.err = configError("%s 必须为字符串列表", key)
		return nil
	}
}

func toInt64(value any) (int64, bool) {
	switch typed := value.(type) {
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case string:
		value, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0, false
		}
		return value, true
	default:
		return 0, false
	}
}

func decodeConfig(v *viper.Viper) (*Config, error) {
	r := &configReader{v: v}
	cfg := &Config{
		HTTP:    decodeHTTP(r),
		BFF:     decodeBFF(r),
		MySQL:   decodeMySQL(r),
		Redis:   decodeRedis(r),
		Session: decodeSession(r),
		Runtime: decodeRuntime(r),
	}
	if r.err != nil {
		return nil, r.err
	}
	adminMap, err := decodeAdmin(v)
	if err != nil {
		return nil, err
	}
	cfg.Admin = adminMap
	return cfg, nil
}

func decodeHTTP(r *configReader) HTTPConfig {
	return HTTPConfig{
		ListenAddr:         r.text("http.listen_addr"),
		CallbackListenAddr: r.text("http.callback_listen_addr"),
		FeishuCallbackPath: r.text("http.feishu_callback_path"),
		TLS: TLSConfig{
			CertFile: r.text("http.tls.cert_file"),
			KeyFile:  r.text("http.tls.key_file"),
		},
		ReadHeaderTimeout: r.duration("http.read_header_timeout"),
		ReadTimeout:       r.duration("http.read_timeout"),
		WriteTimeout:      r.duration("http.write_timeout"),
		IdleTimeout:       r.duration("http.idle_timeout"),
		ShutdownTimeout:   r.duration("http.shutdown_timeout"),
		MaxHeaderBytes:    r.number("http.max_header_bytes"),
		MaxBodyBytes:      r.number64("http.max_body_bytes"),
		MaxResponseBytes:  r.number64("http.max_response_bytes"),
		RateLimit: RateLimitConfig{
			Requests: r.number("http.rate_limit.requests"),
			Window:   r.duration("http.rate_limit.window"),
		},
	}
}

func decodeBFF(r *configReader) BFFConfig {
	return BFFConfig{
		TimeWindow:               r.duration("bff.time_window"),
		NonceRetention:           r.duration("bff.nonce_retention"),
		EncryptionKeyRef:         SecretRef(r.text("bff.encryption_key_ref")),
		SignatureKeyRef:          SecretRef(r.text("bff.signature_key_ref")),
		PreviousEncryptionKeyRef: SecretRef(r.text("bff.previous_encryption_key_ref")),
		PreviousSignatureKeyRef:  SecretRef(r.text("bff.previous_signature_key_ref")),
		EncryptionKeyID:          r.text("bff.encryption_key_id"),
		SigningKeyID:             r.text("bff.signing_key_id"),
		PreviousEncryptionKeyID:  r.text("bff.previous_encryption_key_id"),
		PreviousSigningKeyID:     r.text("bff.previous_signing_key_id"),
		MTLS: MTLSConfig{
			Required:     r.boolean("bff.mtls.required"),
			ClientCAFile: r.text("bff.mtls.client_ca_file"),
		},
	}
}

func decodeMySQL(r *configReader) MySQLConfig {
	return MySQLConfig{
		Name:            r.text("mysql.name"),
		DSNRef:          SecretRef(r.text("mysql.dsn_ref")),
		Timeout:         r.duration("mysql.timeout"),
		MaxOpenConns:    r.number("mysql.max_open_conns"),
		MaxIdleConns:    r.number("mysql.max_idle_conns"),
		ConnMaxLifetime: r.duration("mysql.conn_max_lifetime"),
		ConnMaxIdleTime: r.duration("mysql.conn_max_idle_time"),
	}
}

func decodeRedis(r *configReader) RedisConfig {
	return RedisConfig{
		Name:        r.text("redis.name"),
		Addr:        r.text("redis.addr"),
		Username:    r.text("redis.username"),
		PasswordRef: SecretRef(r.text("redis.password_ref")),
		DB:          r.number("redis.db"),
		Timeout:     r.duration("redis.timeout"),
	}
}

func decodeSession(r *configReader) SessionConfig {
	return SessionConfig{
		ProtectionKeyID:  r.text("session.protection_key_id"),
		ProtectionKeyRef: SecretRef(r.text("session.protection_key_ref")),
	}
}

func decodeRuntime(r *configReader) RuntimeConfig {
	return RuntimeConfig{
		InstanceID: r.text("runtime.instance_id"),
		Review: ReviewRuntimeConfig{
			LeaseDuration:     r.duration("runtime.review.lease_duration"),
			DueAfter:          r.duration("runtime.review.due_after"),
			PersistenceBudget: r.duration("runtime.review.persistence_budget"),
			Interval:          r.duration("runtime.review.interval"),
		},
		Security: SecurityRuntimeConfig{
			RecoveryInterval: r.duration("runtime.security.recovery_interval"),
			WriterID:         r.text("runtime.security.writer_id"),
			InstanceIDs:      r.stringList("runtime.security.instance_ids"),
		},
	}
}

func decodeAdmin(v *viper.Viper) (map[string]any, error) {
	// AllSettings 按叶子键调用 Get，因此 admin 片段内的环境覆盖也会被带入原始映射。
	value := v.AllSettings()["admin"]
	if value == nil {
		return nil, nil
	}
	adminMap, ok := value.(map[string]any)
	if !ok {
		return nil, configError("admin 必须为映射")
	}
	return adminMap, nil
}

func normalizeConfig(cfg *Config) {
	cfg.HTTP.ListenAddr = strings.TrimSpace(cfg.HTTP.ListenAddr)
	cfg.HTTP.CallbackListenAddr = strings.TrimSpace(cfg.HTTP.CallbackListenAddr)
	cfg.HTTP.FeishuCallbackPath = strings.TrimSpace(cfg.HTTP.FeishuCallbackPath)
	cfg.HTTP.TLS.CertFile = strings.TrimSpace(cfg.HTTP.TLS.CertFile)
	cfg.HTTP.TLS.KeyFile = strings.TrimSpace(cfg.HTTP.TLS.KeyFile)
	cfg.BFF.EncryptionKeyRef = normalizeSecretRef(cfg.BFF.EncryptionKeyRef)
	cfg.BFF.SignatureKeyRef = normalizeSecretRef(cfg.BFF.SignatureKeyRef)
	cfg.BFF.PreviousEncryptionKeyRef = normalizeSecretRef(cfg.BFF.PreviousEncryptionKeyRef)
	cfg.BFF.PreviousSignatureKeyRef = normalizeSecretRef(cfg.BFF.PreviousSignatureKeyRef)
	cfg.BFF.EncryptionKeyID = strings.TrimSpace(cfg.BFF.EncryptionKeyID)
	cfg.BFF.SigningKeyID = strings.TrimSpace(cfg.BFF.SigningKeyID)
	cfg.BFF.PreviousEncryptionKeyID = strings.TrimSpace(cfg.BFF.PreviousEncryptionKeyID)
	cfg.BFF.PreviousSigningKeyID = strings.TrimSpace(cfg.BFF.PreviousSigningKeyID)
	cfg.BFF.MTLS.ClientCAFile = strings.TrimSpace(cfg.BFF.MTLS.ClientCAFile)
	cfg.MySQL.Name = strings.TrimSpace(cfg.MySQL.Name)
	cfg.MySQL.DSNRef = normalizeSecretRef(cfg.MySQL.DSNRef)
	cfg.Redis.Name = strings.TrimSpace(cfg.Redis.Name)
	cfg.Redis.Addr = strings.TrimSpace(cfg.Redis.Addr)
	cfg.Redis.Username = strings.TrimSpace(cfg.Redis.Username)
	cfg.Redis.PasswordRef = normalizeSecretRef(cfg.Redis.PasswordRef)
	cfg.Session.ProtectionKeyID = strings.TrimSpace(cfg.Session.ProtectionKeyID)
	cfg.Session.ProtectionKeyRef = normalizeSecretRef(cfg.Session.ProtectionKeyRef)
	cfg.Runtime.InstanceID = strings.TrimSpace(cfg.Runtime.InstanceID)
	cfg.Runtime.Security.WriterID = strings.TrimSpace(cfg.Runtime.Security.WriterID)
	for index := range cfg.Runtime.Security.InstanceIDs {
		cfg.Runtime.Security.InstanceIDs[index] = strings.TrimSpace(cfg.Runtime.Security.InstanceIDs[index])
	}
}

func normalizeSecretRef(ref SecretRef) SecretRef {
	return SecretRef(strings.TrimSpace(string(ref)))
}

func (c *HTTPConfig) validate() error {
	if err := requireText("http.listen_addr", c.ListenAddr); err != nil {
		return err
	}
	if err := validateHostPort("http.listen_addr", c.ListenAddr, true); err != nil {
		return err
	}
	if err := c.validateCallback(); err != nil {
		return err
	}
	if err := requireText("http.tls.cert_file", c.TLS.CertFile); err != nil {
		return err
	}
	if err := requireText("http.tls.key_file", c.TLS.KeyFile); err != nil {
		return err
	}
	durations := []struct {
		path  string
		value time.Duration
	}{
		{"http.read_header_timeout", c.ReadHeaderTimeout},
		{"http.read_timeout", c.ReadTimeout},
		{"http.write_timeout", c.WriteTimeout},
		{"http.idle_timeout", c.IdleTimeout},
		{"http.shutdown_timeout", c.ShutdownTimeout},
	}
	for _, item := range durations {
		if err := requirePositiveDuration(item.path, item.value); err != nil {
			return err
		}
	}
	return c.validateCapacity()
}

// validateCallback 校验可选的独立路由入口；完整入口参数由 ValidateRuntime 强制要求。
func (c *HTTPConfig) validateCallback() error {
	if c.CallbackListenAddr != "" {
		if err := validateHostPort("http.callback_listen_addr", c.CallbackListenAddr, true); err != nil {
			return err
		}
		if c.CallbackListenAddr == c.ListenAddr {
			return configError("http.callback_listen_addr 不得与 http.listen_addr 相同")
		}
	}
	if c.FeishuCallbackPath == "" {
		return nil
	}
	if err := requireText("http.feishu_callback_path", c.FeishuCallbackPath); err != nil {
		return err
	}
	if c.FeishuCallbackPath == "/" {
		return configError("http.feishu_callback_path 必须是以 / 开头的精确路径")
	}
	if strings.ContainsAny(c.FeishuCallbackPath, ":*? \t\r\n") || strings.Contains(c.FeishuCallbackPath, "//") {
		return configError("http.feishu_callback_path 不能包含参数、通配或空白")
	}
	return nil
}

func (c *HTTPConfig) validateCapacity() error {
	limits := []struct {
		path  string
		value int64
	}{
		{"http.max_header_bytes", int64(c.MaxHeaderBytes)},
		{"http.max_body_bytes", c.MaxBodyBytes},
		{"http.max_response_bytes", c.MaxResponseBytes},
	}
	for _, item := range limits {
		if item.value <= 0 {
			return configError("%s 必须大于 0", item.path)
		}
	}
	if c.RateLimit.Requests <= 0 {
		return configError("http.rate_limit.requests 必须大于 0")
	}
	return requirePositiveDuration("http.rate_limit.window", c.RateLimit.Window)
}

func (c *BFFConfig) validate() error {
	if err := requirePositiveDuration("bff.time_window", c.TimeWindow); err != nil {
		return err
	}
	if err := requirePositiveDuration("bff.nonce_retention", c.NonceRetention); err != nil {
		return err
	}
	if err := validateKeyRefs(c); err != nil {
		return err
	}
	if c.NonceRetention < 120*time.Second || c.NonceRetention < 2*c.TimeWindow {
		return configError("bff.nonce_retention 必须不小于 max(120s, 2×bff.time_window)")
	}
	if err := c.validateKeyIDs(); err != nil {
		return err
	}
	if c.MTLS.Required {
		return requireText("bff.mtls.client_ca_file", c.MTLS.ClientCAFile)
	}
	return optionalText("bff.mtls.client_ca_file", c.MTLS.ClientCAFile)
}

// validateKeyIDs 校验可选的密钥标识与上一代引用的成对关系；活跃标识由 ValidateRuntime 强制。
func (c *BFFConfig) validateKeyIDs() error {
	ids := []struct {
		path  string
		value string
	}{
		{"bff.signing_key_id", c.SigningKeyID},
		{"bff.previous_signing_key_id", c.PreviousSigningKeyID},
		{"bff.encryption_key_id", c.EncryptionKeyID},
		{"bff.previous_encryption_key_id", c.PreviousEncryptionKeyID},
	}
	for _, item := range ids {
		if err := validateOptionalIdentifier(item.path, item.value); err != nil {
			return err
		}
	}
	if c.PreviousSigningKeyID != "" && c.PreviousSigningKeyID == c.SigningKeyID {
		return configError("bff.previous_signing_key_id 不得与 bff.signing_key_id 相同")
	}
	if c.PreviousEncryptionKeyID != "" && c.PreviousEncryptionKeyID == c.EncryptionKeyID {
		return configError("bff.previous_encryption_key_id 不得与 bff.encryption_key_id 相同")
	}
	if c.PreviousSignatureKeyRef == "" && c.PreviousSigningKeyID != "" {
		return configError("bff.previous_signing_key_id 需要同时配置 bff.previous_signature_key_ref")
	}
	if c.PreviousEncryptionKeyRef == "" && c.PreviousEncryptionKeyID != "" {
		return configError("bff.previous_encryption_key_id 需要同时配置 bff.previous_encryption_key_ref")
	}
	if c.PreviousSignatureKeyRef != "" && c.PreviousSigningKeyID == "" {
		return configError("bff.previous_signing_key_id 不能为空")
	}
	if c.PreviousEncryptionKeyRef != "" && c.PreviousEncryptionKeyID == "" {
		return configError("bff.previous_encryption_key_id 不能为空")
	}
	return nil
}

// SessionConfig.validate 允许未配置（兼容旧样例），但一旦出现字段就必须成对且合法。
func (c *SessionConfig) validate() error {
	if c.ProtectionKeyID == "" && c.ProtectionKeyRef == "" {
		return nil
	}
	if err := validateOptionalIdentifier("session.protection_key_id", c.ProtectionKeyID); err != nil {
		return err
	}
	if c.ProtectionKeyID == "" {
		return configError("session.protection_key_id 不能为空")
	}
	return validateSecretRef("session.protection_key_ref", c.ProtectionKeyRef, true)
}

// hasRuntimeConfig 判断是否声明了任一 Q-10 运行参数，用于区分旧样例与不完整配置。
func hasRuntimeConfig(r RuntimeConfig) bool {
	return r.InstanceID != "" ||
		r.Review.LeaseDuration != 0 ||
		r.Review.DueAfter != 0 ||
		r.Review.PersistenceBudget != 0 ||
		r.Review.Interval != 0 ||
		r.Security.RecoveryInterval != 0 ||
		r.Security.WriterID != "" ||
		len(r.Security.InstanceIDs) > 0
}

// validateOptionalRuntime 在未声明运行参数时放行旧样例；一旦声明就必须提供完整且合法的值。
func validateOptionalRuntime(r RuntimeConfig) error {
	if !hasRuntimeConfig(r) {
		return nil
	}
	return validateRuntimeConfig(r)
}

// validateRuntimeConfig 校验运行参数的结构与正值约束，不补任何默认值。
func validateRuntimeConfig(r RuntimeConfig) error {
	if r.InstanceID == "" {
		return configError("runtime.instance_id 不能为空")
	}
	if err := validateOptionalIdentifier("runtime.instance_id", r.InstanceID); err != nil {
		return err
	}
	durations := []struct {
		path  string
		value time.Duration
	}{
		{"runtime.review.lease_duration", r.Review.LeaseDuration},
		{"runtime.review.due_after", r.Review.DueAfter},
		{"runtime.review.persistence_budget", r.Review.PersistenceBudget},
		{"runtime.review.interval", r.Review.Interval},
		{"runtime.security.recovery_interval", r.Security.RecoveryInterval},
	}
	for _, item := range durations {
		if item.value <= 0 {
			return configError("%s 必须大于 0", item.path)
		}
	}
	if r.Security.WriterID == "" {
		return configError("runtime.security.writer_id 不能为空")
	}
	if err := validateOptionalIdentifier("runtime.security.writer_id", r.Security.WriterID); err != nil {
		return err
	}
	if len(r.Security.InstanceIDs) == 0 {
		return configError("runtime.security.instance_ids 不能为空")
	}
	seen := make(map[string]struct{}, len(r.Security.InstanceIDs))
	for _, instanceID := range r.Security.InstanceIDs {
		if instanceID == "" {
			return configError("runtime.security.instance_ids 不能包含空标识")
		}
		if err := validateOptionalIdentifier("runtime.security.instance_ids", instanceID); err != nil {
			return err
		}
		if _, duplicate := seen[instanceID]; duplicate {
			return configError("runtime.security.instance_ids 不能包含重复标识")
		}
		seen[instanceID] = struct{}{}
	}
	return nil
}

// _MAX_RUNTIME_IDENTIFIER_LENGTH 与冻结的 128 字符外部/主体标识上限一致。
const _MAX_RUNTIME_IDENTIFIER_LENGTH = 128

// validateOptionalIdentifier 校验可省的稳定标识；空值返回 nil，由调用方决定是否必填。
func validateOptionalIdentifier(path, value string) error {
	if value == "" {
		return nil
	}
	if err := requireText(path, value); err != nil {
		return err
	}
	if utf8.RuneCountInString(value) > _MAX_RUNTIME_IDENTIFIER_LENGTH {
		return configError("%s 不得超过 %d 字符", path, _MAX_RUNTIME_IDENTIFIER_LENGTH)
	}
	return nil
}

func validateKeyRefs(c *BFFConfig) error {
	refs := []struct {
		path     string
		ref      SecretRef
		required bool
	}{
		{"bff.encryption_key_ref", c.EncryptionKeyRef, true},
		{"bff.signature_key_ref", c.SignatureKeyRef, true},
		{"bff.previous_encryption_key_ref", c.PreviousEncryptionKeyRef, false},
		{"bff.previous_signature_key_ref", c.PreviousSignatureKeyRef, false},
	}
	for _, item := range refs {
		if err := validateSecretRef(item.path, item.ref, item.required); err != nil {
			return err
		}
	}
	for i := range refs {
		if refs[i].ref == "" {
			continue
		}
		for j := i + 1; j < len(refs); j++ {
			if refs[j].ref != "" && refs[i].ref == refs[j].ref {
				return configError("%s 与 %s 不得使用同一密钥引用", refs[j].path, refs[i].path)
			}
		}
	}
	return nil
}

func (c *MySQLConfig) validate() error {
	if err := requireText("mysql.name", c.Name); err != nil {
		return err
	}
	if err := validateSecretRef("mysql.dsn_ref", c.DSNRef, true); err != nil {
		return err
	}
	if err := requireNonNegativeDuration("mysql.timeout", c.Timeout); err != nil {
		return err
	}
	if err := requireNonNegativeInt("mysql.max_open_conns", c.MaxOpenConns); err != nil {
		return err
	}
	if err := requireNonNegativeInt("mysql.max_idle_conns", c.MaxIdleConns); err != nil {
		return err
	}
	if err := requireNonNegativeDuration("mysql.conn_max_lifetime", c.ConnMaxLifetime); err != nil {
		return err
	}
	return requireNonNegativeDuration("mysql.conn_max_idle_time", c.ConnMaxIdleTime)
}

func (c *RedisConfig) validate() error {
	if err := requireText("redis.name", c.Name); err != nil {
		return err
	}
	if err := requireText("redis.addr", c.Addr); err != nil {
		return err
	}
	if err := validateHostPort("redis.addr", c.Addr, false); err != nil {
		return err
	}
	if err := optionalText("redis.username", c.Username); err != nil {
		return err
	}
	if err := validateSecretRef("redis.password_ref", c.PasswordRef, false); err != nil {
		return err
	}
	if err := requireNonNegativeInt("redis.db", c.DB); err != nil {
		return err
	}
	return requireNonNegativeDuration("redis.timeout", c.Timeout)
}

func requireText(path, value string) error {
	if strings.TrimSpace(value) != value {
		return configError("%s 未归一化，含首尾空白", path)
	}
	if value == "" {
		return configError("%s 不能为空", path)
	}
	if strings.ContainsAny(value, "\r\n\t") {
		return configError("%s 不能包含控制字符", path)
	}
	return nil
}

func optionalText(path, value string) error {
	if value == "" {
		return nil
	}
	return requireText(path, value)
}

func validateHostPort(path, value string, allowEmptyHost bool) error {
	if strings.ContainsAny(value, " \r\n\t") {
		return configError("%s 不能包含空白字符", path)
	}
	host, portText, err := net.SplitHostPort(value)
	if err != nil {
		return configError("%s 必须为 host:port 格式", path)
	}
	if !allowEmptyHost && host == "" {
		return configError("%s 缺少主机地址", path)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return configError("%s 的端口必须在 1 到 65535 之间", path)
	}
	return nil
}

func validateSecretRef(path string, ref SecretRef, required bool) error {
	text := string(ref)
	if text == "" {
		if required {
			return configError("%s 不能为空", path)
		}
		return nil
	}
	if strings.TrimSpace(text) != text {
		return configError("%s 未归一化，含首尾空白", path)
	}
	if strings.ContainsAny(text, "\r\n\t") {
		return configError("%s 不能包含控制字符", path)
	}
	if name, ok := strings.CutPrefix(text, _SECRET_ENV_PREFIX); ok {
		if !isEnvName(name) {
			return configError("%s 的 env 引用名不合法", path)
		}
		return nil
	}
	if file, ok := strings.CutPrefix(text, _SECRET_FILE_PREFIX); ok {
		if strings.TrimSpace(file) == "" {
			return configError("%s 的 file 引用路径不能为空", path)
		}
		return nil
	}
	return configError("%s 必须使用 env: 或 file: 引用，禁止写入明文", path)
}

func isEnvName(name string) bool {
	if name == "" {
		return false
	}
	for index, char := range name {
		if char == '_' || (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') {
			continue
		}
		if index > 0 && char >= '0' && char <= '9' {
			continue
		}
		return false
	}
	return true
}

func requirePositiveDuration(path string, value time.Duration) error {
	if value <= 0 {
		return configError("%s 必须大于 0", path)
	}
	return nil
}

func requireNonNegativeDuration(path string, value time.Duration) error {
	if value < 0 {
		return configError("%s 不能为负数", path)
	}
	return nil
}

func requireNonNegativeInt(path string, value int) error {
	if value < 0 {
		return configError("%s 不能为负数", path)
	}
	return nil
}

func configError(format string, args ...any) error {
	return uerror.Errorf(packet.ErrorCode_UNKNOWN, "校验配置失败: "+format, args...)
}
