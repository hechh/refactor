package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const validYAML = `http:
  listen_addr: "127.0.0.1:18443"
  tls:
    cert_file: "configs/local/tls/admin.example.crt"
    key_file: "configs/local/tls/admin.example.key"
  read_header_timeout: 3s
  read_timeout: 15s
  write_timeout: 15s
  idle_timeout: 60s
  shutdown_timeout: 15s
  max_header_bytes: 16384
  max_body_bytes: 1048576
  max_response_bytes: 1048576
  rate_limit:
    requests: 60
    window: 1m
bff:
  time_window: 2m
  nonce_retention: 4m
  encryption_key_ref: "env:TEST_BFF_ENCRYPTION_KEY"
  signature_key_ref: "env:TEST_BFF_SIGNATURE_KEY"
mysql:
  name: "admin"
  dsn_ref: "env:TEST_MYSQL_DSN"
redis:
  name: "admin"
  addr: "127.0.0.1:16379"
admin:
  feishu:
    tenant_key: "tenant_synthetic"
    app_id: "cli_synthetic"
    app_secret_ref: "env:TEST_FEISHU_APP_SECRET"
    verification_token_ref: "env:TEST_FEISHU_VERIFICATION_TOKEN"
    encrypt_key_ref: "env:TEST_FEISHU_ENCRYPT_KEY"
  review:
    batch_size: 100
    batch_timeout: 30s
    query_timeout: 5s
    retry_limit: 2
    retry_interval: 1s
    budget: 10m
`

func writeYAMLFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入测试配置失败: %v", err)
	}
	return path
}

func validConfig() *Config {
	return &Config{
		HTTP: HTTPConfig{
			ListenAddr: "127.0.0.1:18443",
			TLS: TLSConfig{
				CertFile: "configs/local/tls/admin.example.crt",
				KeyFile:  "configs/local/tls/admin.example.key",
			},
			ReadHeaderTimeout: 3 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       60 * time.Second,
			ShutdownTimeout:   15 * time.Second,
			MaxHeaderBytes:    16384,
			MaxBodyBytes:      1048576,
			MaxResponseBytes:  1048576,
			RateLimit:         RateLimitConfig{Requests: 60, Window: time.Minute},
		},
		BFF: BFFConfig{
			TimeWindow:       2 * time.Minute,
			NonceRetention:   4 * time.Minute,
			EncryptionKeyRef: "env:TEST_BFF_ENCRYPTION_KEY",
			SignatureKeyRef:  "env:TEST_BFF_SIGNATURE_KEY",
		},
		MySQL: MySQLConfig{
			Name:   "admin",
			DSNRef: "env:TEST_MYSQL_DSN",
		},
		Redis: RedisConfig{
			Name: "admin",
			Addr: "127.0.0.1:16379",
		},
		Admin: map[string]any{
			"feishu": map[string]any{"tenant_key": "tenant_synthetic"},
			"review": map[string]any{"budget": "10m"},
		},
	}
}

func requireConfigError(t *testing.T, err error, wantField string, forbidden ...string) {
	t.Helper()

	requireUnknownError(t, err, wantField)
	for _, secret := range forbidden {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("错误信息泄漏了敏感值: got %q，不应包含 %q", err.Error(), secret)
		}
	}
}

// requireUnknownError 断言错误为带 UNKNOWN 码的 *uerror.UError，且消息含指定片段。
func requireUnknownError(t *testing.T, err error, wantMessage string) {
	t.Helper()

	if err == nil {
		t.Fatalf("期望返回 *uerror.UError 且消息包含 %q，实际 got err=nil", wantMessage)
	}
	var gotErr *uerror.UError
	if !errors.As(err, &gotErr) {
		t.Fatalf("错误类型 got %T，期望 *uerror.UError: %v", err, err)
	}
	if got := gotErr.GetCode(); got != int32(packet.ErrorCode_UNKNOWN) {
		t.Errorf("错误码 got %d，期望 %d", got, int32(packet.ErrorCode_UNKNOWN))
	}
	if !strings.Contains(err.Error(), wantMessage) {
		t.Errorf("错误信息 got %q，期望包含 %q", err.Error(), wantMessage)
	}
}

// Test_Load_ExampleConfig 验证仓库内本地合成样例可以加载并通过校验。
func Test_Load_ExampleConfig(t *testing.T) {
	t.Run("[BR-20/BR-22] 本地样例可加载并通过校验", func(t *testing.T) {
		path := filepath.Join("..", "..", "configs", "local", "config.example.yaml")
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("加载本地样例失败: %v", err)
		}
		if cfg.HTTP.ListenAddr != "127.0.0.1:18443" {
			t.Errorf("HTTP.ListenAddr got %q，期望 %q", cfg.HTTP.ListenAddr, "127.0.0.1:18443")
		}
		if cfg.HTTP.MaxBodyBytes <= 0 {
			t.Errorf("HTTP.MaxBodyBytes got %d，期望大于 0", cfg.HTTP.MaxBodyBytes)
		}
		if cfg.BFF.EncryptionKeyRef == "" || cfg.BFF.SignatureKeyRef == "" {
			t.Errorf("BFF 密钥引用 got %q/%q，期望非空引用", cfg.BFF.EncryptionKeyRef, cfg.BFF.SignatureKeyRef)
		}
		if cfg.Admin == nil {
			t.Error("Admin 片段 got nil，期望保留原始片段供模块解析")
		}
		review, ok := cfg.Admin["review"].(map[string]any)
		if !ok {
			t.Fatalf("Admin.review 类型 got %T，期望 map[string]any", cfg.Admin["review"])
		}
		if got := review["batch_size"]; got != 100 {
			t.Errorf("Admin.review.batch_size got %v，期望整数 100", got)
		}
		if err := cfg.Validate(); err != nil {
			t.Errorf("加载后的配置不能再次通过 Validate: %v", err)
		}
	})
}

// Test_Load_NormalizesOptionalFields 验证可省项在加载时归一化且 Validate 不回填缺省值。
func Test_Load_NormalizesOptionalFields(t *testing.T) {
	t.Run("[BR-20/BR-23] 可省项加载时归一化，Validate 不回填缺省值", func(t *testing.T) {
		content := strings.Replace(
			validYAML,
			`listen_addr: "127.0.0.1:18443"`,
			`listen_addr: "  127.0.0.1:18443  "`,
			1,
		)
		cfg, err := Load(writeYAMLFile(t, content))
		if err != nil {
			t.Fatalf("加载最小配置失败: %v", err)
		}
		if cfg.HTTP.ListenAddr != "127.0.0.1:18443" {
			t.Errorf("HTTP.ListenAddr got %q，期望去除首尾空白后的 %q", cfg.HTTP.ListenAddr, "127.0.0.1:18443")
		}
		if cfg.BFF.MTLS.Required {
			t.Error("BFF.MTLS.Required got true，期望可省时归一化为 false")
		}
		if cfg.BFF.PreviousEncryptionKeyRef != "" || cfg.BFF.PreviousSignatureKeyRef != "" {
			t.Errorf(
				"上一代密钥引用 got %q/%q，期望可省时为空",
				cfg.BFF.PreviousEncryptionKeyRef,
				cfg.BFF.PreviousSignatureKeyRef,
			)
		}
		if cfg.MySQL.MaxOpenConns != 0 || cfg.MySQL.MaxIdleConns != 0 {
			t.Errorf(
				"MySQL 连接池 got %d/%d，期望可省时为 0",
				cfg.MySQL.MaxOpenConns,
				cfg.MySQL.MaxIdleConns,
			)
		}
		if cfg.Redis.DB != 0 || cfg.Redis.Username != "" || cfg.Redis.PasswordRef != "" {
			t.Errorf(
				"Redis 可省项 got %d/%q/%q，期望 0/空/空",
				cfg.Redis.DB,
				cfg.Redis.Username,
				cfg.Redis.PasswordRef,
			)
		}
		if err := cfg.Validate(); err != nil {
			t.Errorf("归一化后的配置未通过 Validate: %v", err)
		}
	})

	t.Run("[BR-23] 直接构造未归一化的值不通过 Validate", func(t *testing.T) {
		cfg := validConfig()
		cfg.HTTP.ListenAddr = " 127.0.0.1:18443 "
		err := cfg.Validate()
		requireConfigError(t, err, "http.listen_addr")
		if cfg.HTTP.ListenAddr != " 127.0.0.1:18443 " {
			t.Errorf("Validate 改写了输入 got %q，期望保持未归一化值", cfg.HTTP.ListenAddr)
		}
	})
}

// Test_Load_AppliesEnvironment 验证 ADMIN_BACKEND_ 环境变量覆盖公共字段与 admin 原始片段。
func Test_Load_AppliesEnvironment(t *testing.T) {
	t.Run("[BR-20/BR-22/BR-07] ADMIN_BACKEND_ 环境变量覆盖公共字段与 admin 片段", func(t *testing.T) {
		path := writeYAMLFile(t, validYAML)
		t.Setenv("ADMIN_BACKEND_HTTP_LISTEN_ADDR", "127.0.0.1:19443")
		t.Setenv("ADMIN_BACKEND_HTTP_MAX_BODY_BYTES", "2048")
		t.Setenv("ADMIN_BACKEND_BFF_MTLS_REQUIRED", "true")
		t.Setenv("ADMIN_BACKEND_BFF_MTLS_CLIENT_CA_FILE", "configs/local/tls/ca.example.pem")
		t.Setenv("ADMIN_BACKEND_ADMIN_REVIEW_BUDGET", "12m")

		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("加载环境覆盖配置失败: %v", err)
		}
		if cfg.HTTP.ListenAddr != "127.0.0.1:19443" {
			t.Errorf("HTTP.ListenAddr got %q，期望环境覆盖值 %q", cfg.HTTP.ListenAddr, "127.0.0.1:19443")
		}
		if cfg.HTTP.MaxBodyBytes != 2048 {
			t.Errorf("HTTP.MaxBodyBytes got %d，期望环境覆盖值 2048", cfg.HTTP.MaxBodyBytes)
		}
		if !cfg.BFF.MTLS.Required || cfg.BFF.MTLS.ClientCAFile != "configs/local/tls/ca.example.pem" {
			t.Errorf(
				"BFF.MTLS got required=%v ca=%q，期望环境覆盖值 true/%q",
				cfg.BFF.MTLS.Required,
				cfg.BFF.MTLS.ClientCAFile,
				"configs/local/tls/ca.example.pem",
			)
		}
		review, ok := cfg.Admin["review"].(map[string]any)
		if !ok {
			t.Fatalf("Admin.review 类型 got %T，期望 map[string]any", cfg.Admin["review"])
		}
		if got := review["budget"]; got != "12m" {
			t.Errorf("Admin.review.budget got %v，期望环境覆盖值 %q", got, "12m")
		}
	})
}

// Test_Validate_DirectConstruction 验证直接构造配置的校验、拒绝与敏感值脱敏。
func Test_Validate_DirectConstruction(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(cfg *Config)
		wantField string
		forbidden []string
	}{
		{
			name: "[BR-20/BR-22] 已归一化的直接构造配置通过校验",
		},
		{
			name: "[BR-20] HTTPS 服务端证书缺失",
			mutate: func(cfg *Config) {
				cfg.HTTP.TLS.CertFile = ""
			},
			wantField: "http.tls.cert_file",
		},
		{
			name: "[BR-20/BR-22] 监听地址缺少端口",
			mutate: func(cfg *Config) {
				cfg.HTTP.ListenAddr = "127.0.0.1"
			},
			wantField: "http.listen_addr",
		},
		{
			name: "[BR-20/BR-22] 监听地址含空白字符",
			mutate: func(cfg *Config) {
				cfg.HTTP.ListenAddr = "127.0.0.1 :18443"
			},
			wantField: "http.listen_addr",
		},
		{
			name: "[BR-20] 强制 mTLS 但缺少客户端 CA 文件",
			mutate: func(cfg *Config) {
				cfg.BFF.MTLS.Required = true
			},
			wantField: "bff.mtls.client_ca_file",
		},
		{
			name: "[BR-20] BFF 请求时间窗为零",
			mutate: func(cfg *Config) {
				cfg.BFF.TimeWindow = 0
			},
			wantField: "bff.time_window",
		},
		{
			name: "[BR-20] 加密与签名复用同一密钥引用",
			mutate: func(cfg *Config) {
				cfg.BFF.SignatureKeyRef = cfg.BFF.EncryptionKeyRef
			},
			wantField: "bff.signature_key_ref",
		},
		{
			name: "[BR-20] 上一代加密密钥复用当前加密密钥引用",
			mutate: func(cfg *Config) {
				cfg.BFF.PreviousEncryptionKeyRef = cfg.BFF.EncryptionKeyRef
			},
			wantField: "bff.previous_encryption_key_ref",
		},
		{
			name: "[BR-20] 密钥引用写入明文时不回显该值",
			mutate: func(cfg *Config) {
				cfg.BFF.EncryptionKeyRef = SecretRef("plain-super-secret-key")
			},
			wantField: "bff.encryption_key_ref",
			forbidden: []string{"plain-super-secret-key"},
		},
		{
			name: "[BR-20] 环境变量引用名不合法时不回显引用",
			mutate: func(cfg *Config) {
				cfg.BFF.EncryptionKeyRef = SecretRef("env:1BAD")
			},
			wantField: "bff.encryption_key_ref",
			forbidden: []string{"1BAD"},
		},
		{
			name: "[BR-20] MySQL DSN 引用写入明文时不回显该值",
			mutate: func(cfg *Config) {
				cfg.MySQL.DSNRef = SecretRef("mysql://root:dsn-secret@127.0.0.1:3306/admin")
			},
			wantField: "mysql.dsn_ref",
			forbidden: []string{"dsn-secret"},
		},
		{
			name: "[BR-22] 响应字节上限未设置",
			mutate: func(cfg *Config) {
				cfg.HTTP.MaxResponseBytes = 0
			},
			wantField: "http.max_response_bytes",
		},
		{
			name: "[BR-22] 请求体字节上限为负数",
			mutate: func(cfg *Config) {
				cfg.HTTP.MaxBodyBytes = -1
			},
			wantField: "http.max_body_bytes",
		},
		{
			name: "[BR-22] 限流窗口为零",
			mutate: func(cfg *Config) {
				cfg.HTTP.RateLimit.Window = 0
			},
			wantField: "http.rate_limit.window",
		},
		{
			name: "[BR-22] 限流请求数为零",
			mutate: func(cfg *Config) {
				cfg.HTTP.RateLimit.Requests = 0
			},
			wantField: "http.rate_limit.requests",
		},
		{
			name: "[BR-22] 服务端读取超时为零",
			mutate: func(cfg *Config) {
				cfg.HTTP.ReadTimeout = 0
			},
			wantField: "http.read_timeout",
		},
		{
			name: "[BR-19] Redis 地址缺失",
			mutate: func(cfg *Config) {
				cfg.Redis.Addr = ""
			},
			wantField: "redis.addr",
		},
		{
			name: "[BR-19] Redis 端口越界",
			mutate: func(cfg *Config) {
				cfg.Redis.Addr = "127.0.0.1:70000"
			},
			wantField: "redis.addr",
		},
		{
			name: "[BR-19] Redis 超时为负数",
			mutate: func(cfg *Config) {
				cfg.Redis.Timeout = -time.Second
			},
			wantField: "redis.timeout",
		},
		{
			name: "[BR-23] MySQL 数据源引用缺失",
			mutate: func(cfg *Config) {
				cfg.MySQL.DSNRef = ""
			},
			wantField: "mysql.dsn_ref",
		},
		{
			name: "[BR-23] admin 配置片段缺失",
			mutate: func(cfg *Config) {
				cfg.Admin = nil
			},
			wantField: "admin",
		},
		{
			name: "[BR-23] MySQL 连接池参数为负数",
			mutate: func(cfg *Config) {
				cfg.MySQL.MaxOpenConns = -1
			},
			wantField: "mysql.max_open_conns",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			if tc.mutate != nil {
				tc.mutate(cfg)
			}
			err := cfg.Validate()
			if tc.wantField == "" {
				if err != nil {
					t.Fatalf("直接构造的有效配置校验失败: %v", err)
				}
				return
			}
			requireConfigError(t, err, tc.wantField, tc.forbidden...)
		})
	}

	t.Run("[BR-23] nil 配置对象被拒绝", func(t *testing.T) {
		var cfg *Config
		requireConfigError(t, cfg.Validate(), "配置对象")
	})
}

// Test_Load_Errors 验证加载期错误、未知项拒绝与非法值错误信息脱敏。
func Test_Load_Errors(t *testing.T) {
	t.Run("[BR-23] 配置文件不存在时失败", func(t *testing.T) {
		_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
		requireUnknownError(t, err, "读取配置文件失败")
	})

	t.Run("[BR-23] YAML 语法错误时失败", func(t *testing.T) {
		_, err := Load(writeYAMLFile(t, "http: [\n"))
		requireUnknownError(t, err, "读取配置文件失败")
	})

	t.Run("[BR-22] 加载后的非法容量值被校验拒绝", func(t *testing.T) {
		content := strings.Replace(validYAML, "max_response_bytes: 1048576", "max_response_bytes: 0", 1)
		_, err := Load(writeYAMLFile(t, content))
		requireConfigError(t, err, "http.max_response_bytes")
	})

	t.Run("[BR-20] 环境启用 mTLS 但缺少客户端 CA 时被校验拒绝", func(t *testing.T) {
		path := writeYAMLFile(t, validYAML)
		t.Setenv("ADMIN_BACKEND_BFF_MTLS_REQUIRED", "true")
		_, err := Load(path)
		requireConfigError(t, err, "bff.mtls.client_ca_file")
	})

	t.Run("[BR-23] 未知配置项在加载时被拒绝", func(t *testing.T) {
		_, err := Load(writeYAMLFile(t, validYAML+"unknown_key: true\n"))
		requireConfigError(t, err, "unknown_key")
	})

	t.Run("[BR-20] 非法时长错误不回显原始值", func(t *testing.T) {
		content := strings.Replace(validYAML, "shutdown_timeout: 15s", "shutdown_timeout: secret-duration-value", 1)
		_, err := Load(writeYAMLFile(t, content))
		requireConfigError(t, err, "http.shutdown_timeout", "secret-duration-value")
	})
}
