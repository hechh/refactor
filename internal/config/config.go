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
	HTTP  HTTPConfig     `mapstructure:"http"`  // HTTP/TLS、容量与停机参数
	BFF   BFFConfig      `mapstructure:"bff"`   // BFF 保护参数与密钥引用
	MySQL MySQLConfig    `mapstructure:"mysql"` // MySQL 连接与连接池参数
	Redis RedisConfig    `mapstructure:"redis"` // 单分片 Redis 连接参数
	Admin map[string]any `mapstructure:"admin"` // admin 模块私有配置片段
}

// HTTPConfig 是 HTTPS 接入、请求处理时限与容量上限配置。
type HTTPConfig struct {
	ListenAddr        string          `mapstructure:"listen_addr"`         // 监听地址，格式为 host:port
	TLS               TLSConfig       `mapstructure:"tls"`                 // 服务端 HTTPS 证书文件
	ReadHeaderTimeout time.Duration   `mapstructure:"read_header_timeout"` // 读取请求头超时，必须大于 0
	ReadTimeout       time.Duration   `mapstructure:"read_timeout"`        // 读取整个请求超时，必须大于 0
	WriteTimeout      time.Duration   `mapstructure:"write_timeout"`       // 写响应超时，必须大于 0
	IdleTimeout       time.Duration   `mapstructure:"idle_timeout"`        // 空闲连接超时，必须大于 0
	ShutdownTimeout   time.Duration   `mapstructure:"shutdown_timeout"`    // 停机排空预算，必须大于 0
	MaxHeaderBytes    int             `mapstructure:"max_header_bytes"`    // 请求头字节上限，必须大于 0
	MaxBodyBytes      int64           `mapstructure:"max_body_bytes"`      // 解密前请求体字节上限，必须大于 0
	MaxResponseBytes  int64           `mapstructure:"max_response_bytes"`  // 响应字节上限，必须大于 0
	RateLimit         RateLimitConfig `mapstructure:"rate_limit"`          // 请求限流窗口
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
	if len(c.Admin) == 0 {
		return configError("admin 片段缺失")
	}
	return nil
}

// knownDefaults 返回全部公共配置键及其加载期归一化值。
// 必填键只登记零值以接收环境注入，零值仍会被 Validate 拒绝，不构成可用默认配置。
func knownDefaults() map[string]any {
	return map[string]any{
		"http.listen_addr":                "",
		"http.tls.cert_file":              "",
		"http.tls.key_file":               "",
		"http.read_header_timeout":        time.Duration(0),
		"http.read_timeout":               time.Duration(0),
		"http.write_timeout":              time.Duration(0),
		"http.idle_timeout":               time.Duration(0),
		"http.shutdown_timeout":           time.Duration(0),
		"http.max_header_bytes":           0,
		"http.max_body_bytes":             int64(0),
		"http.max_response_bytes":         int64(0),
		"http.rate_limit.requests":        0,
		"http.rate_limit.window":          time.Duration(0),
		"bff.time_window":                 time.Duration(0),
		"bff.nonce_retention":             time.Duration(0),
		"bff.encryption_key_ref":          "",
		"bff.signature_key_ref":           "",
		"bff.previous_encryption_key_ref": "",
		"bff.previous_signature_key_ref":  "",
		"bff.mtls.required":               false,
		"bff.mtls.client_ca_file":         "",
		"mysql.name":                      "",
		"mysql.dsn_ref":                   "",
		"mysql.timeout":                   time.Duration(0),
		"mysql.max_open_conns":            0,
		"mysql.max_idle_conns":            0,
		"mysql.conn_max_lifetime":         time.Duration(0),
		"mysql.conn_max_idle_time":        time.Duration(0),
		"redis.name":                      "",
		"redis.addr":                      "",
		"redis.username":                  "",
		"redis.password_ref":              "",
		"redis.db":                        0,
		"redis.timeout":                   time.Duration(0),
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
		HTTP:  decodeHTTP(r),
		BFF:   decodeBFF(r),
		MySQL: decodeMySQL(r),
		Redis: decodeRedis(r),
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
		ListenAddr: r.text("http.listen_addr"),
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
	cfg.HTTP.TLS.CertFile = strings.TrimSpace(cfg.HTTP.TLS.CertFile)
	cfg.HTTP.TLS.KeyFile = strings.TrimSpace(cfg.HTTP.TLS.KeyFile)
	cfg.BFF.EncryptionKeyRef = normalizeSecretRef(cfg.BFF.EncryptionKeyRef)
	cfg.BFF.SignatureKeyRef = normalizeSecretRef(cfg.BFF.SignatureKeyRef)
	cfg.BFF.PreviousEncryptionKeyRef = normalizeSecretRef(cfg.BFF.PreviousEncryptionKeyRef)
	cfg.BFF.PreviousSignatureKeyRef = normalizeSecretRef(cfg.BFF.PreviousSignatureKeyRef)
	cfg.BFF.MTLS.ClientCAFile = strings.TrimSpace(cfg.BFF.MTLS.ClientCAFile)
	cfg.MySQL.Name = strings.TrimSpace(cfg.MySQL.Name)
	cfg.MySQL.DSNRef = normalizeSecretRef(cfg.MySQL.DSNRef)
	cfg.Redis.Name = strings.TrimSpace(cfg.Redis.Name)
	cfg.Redis.Addr = strings.TrimSpace(cfg.Redis.Addr)
	cfg.Redis.Username = strings.TrimSpace(cfg.Redis.Username)
	cfg.Redis.PasswordRef = normalizeSecretRef(cfg.Redis.PasswordRef)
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
	if c.MTLS.Required {
		return requireText("bff.mtls.client_ca_file", c.MTLS.ClientCAFile)
	}
	return optionalText("bff.mtls.client_ca_file", c.MTLS.ClientCAFile)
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
