package bootstrap

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	miniredisv2 "github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"platform-admin/framework/lifecycle"
	"platform-admin/framework/middleware"
	"platform-admin/framework/packet"
	"platform-admin/internal/config"
	"platform-admin/internal/module/admin"
	"platform-admin/pkg/database"
	"platform-admin/pkg/redispool"
	"platform-admin/pkg/redispool/adapter/goredis"
	miniredisadapter "platform-admin/pkg/redispool/adapter/miniredis"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	_bootstrapTestTenant = "tenant_bootstrap_test"
	_bootstrapTestNow    = "2026-12-17T04:00:00Z"
)

// bootstrapTestClock 是测试注入的可推进时钟。
type bootstrapTestClock struct {
	mu  sync.Mutex
	now time.Time
}

var _ middleware.IClock = (*bootstrapTestClock)(nil)

func newBootstrapTestClock(now time.Time) *bootstrapTestClock {
	return &bootstrapTestClock{now: now}
}

// Now 返回测试时钟当前时间。
func (c *bootstrapTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance 推进测试时钟。
func (c *bootstrapTestClock) Advance(duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(duration)
}

// bootstrapTestLogger 丢弃日志；需要通过日志断言时由用例自行构造。
func bootstrapTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// writeBootstrapTestCertificate 生成仅用于本测试文件的临时自签证书与 CA 文件。
func writeBootstrapTestCertificate(t *testing.T) (string, string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成测试私钥失败: %v", err)
	}
	template := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "bootstrap-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("签发测试证书失败: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("编码测试私钥失败: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	dir := t.TempDir()
	certFile := filepath.Join(dir, "server.crt")
	keyFile := filepath.Join(dir, "server.key")
	caFile := filepath.Join(dir, "ca.pem")
	for path, content := range map[string][]byte{certFile: certPEM, keyFile: keyPEM, caFile: certPEM} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatalf("写入测试证书文件 %s 失败: %v", path, err)
		}
	}
	return certFile, keyFile, caFile
}

// writeBootstrapTestMTLSCertificates 生成带独立 CA 的服务端/客户端证书，供真实 TLS 握手测试。
func writeBootstrapTestMTLSCertificates(t *testing.T) (string, string, string, string, string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成测试 CA 私钥失败: %v", err)
	}
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成测试服务端私钥失败: %v", err)
	}
	clientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成测试客户端私钥失败: %v", err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "bootstrap-test-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("签发测试 CA 失败: %v", err)
	}
	serverTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "bootstrap-test-server"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, caTemplate, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("签发测试服务端证书失败: %v", err)
	}
	clientTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(3),
		Subject:               pkix.Name{CommonName: "bootstrap-test-client"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	clientDER, err := x509.CreateCertificate(rand.Reader, clientTemplate, caTemplate, &clientKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("签发测试客户端证书失败: %v", err)
	}
	dir := t.TempDir()
	caFile := writeBootstrapTestPEM(t, dir, "ca.pem", &pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	serverCert, serverKeyFile := writeBootstrapTestKeyPair(t, dir, "server", serverDER, serverKey)
	clientCert, clientKeyFile := writeBootstrapTestKeyPair(t, dir, "client", clientDER, clientKey)
	return serverCert, serverKeyFile, caFile, clientCert, clientKeyFile
}

// writeBootstrapTestPEM 将单个 PEM 块写入临时目录并返回路径。
func writeBootstrapTestPEM(t *testing.T, dir, name string, block *pem.Block) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("写入测试 PEM 文件 %s 失败: %v", path, err)
	}
	return path
}

// writeBootstrapTestKeyPair 写入证书与私钥 PEM 并返回两个文件路径。
func writeBootstrapTestKeyPair(
	t *testing.T,
	dir string,
	prefix string,
	certDER []byte,
	key *ecdsa.PrivateKey,
) (string, string) {
	t.Helper()
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("编码测试私钥失败: %v", err)
	}
	certFile := writeBootstrapTestPEM(t, dir, prefix+".crt", &pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyFile := writeBootstrapTestPEM(t, dir, prefix+".key", &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certFile, keyFile
}

func closeBootstrapTestResponse(t *testing.T, response *http.Response) {
	t.Helper()
	if response == nil {
		return
	}
	if err := response.Body.Close(); err != nil {
		t.Errorf("关闭测试响应体失败: %v", err)
	}
}

// newBootstrapTestConfig 构造满足直接构造校验与 Q-10 完整运行参数的合成配置。
func newBootstrapTestConfig(t *testing.T) *config.Config {
	t.Helper()
	certFile, keyFile, _ := writeBootstrapTestCertificate(t)
	t.Setenv("BOOTSTRAP_TEST_MYSQL_DSN", "admin-user:admin-pass@tcp(127.0.0.1:3306)/admin?parseTime=true")
	t.Setenv("BOOTSTRAP_TEST_BFF_ENC", strings.Repeat("e", 32))
	t.Setenv("BOOTSTRAP_TEST_BFF_SIG", strings.Repeat("s", 40))
	t.Setenv("BOOTSTRAP_TEST_SESSION_KEY", strings.Repeat("p", 32))
	t.Setenv("BOOTSTRAP_TEST_FEISHU_APP_SECRET", "bootstrap-test-app-secret")
	t.Setenv("BOOTSTRAP_TEST_FEISHU_VERIFICATION", "bootstrap-test-verification-token")
	t.Setenv("BOOTSTRAP_TEST_FEISHU_ENCRYPT", "bootstrap-test-encrypt-key")
	cfg := &config.Config{
		HTTP: config.HTTPConfig{
			ListenAddr:         "127.0.0.1:19443",
			CallbackListenAddr: "127.0.0.1:19444",
			FeishuCallbackPath: "/feishu/events",
			TLS:                config.TLSConfig{CertFile: certFile, KeyFile: keyFile},
			ReadHeaderTimeout:  time.Second,
			ReadTimeout:        2 * time.Second,
			WriteTimeout:       2 * time.Second,
			IdleTimeout:        30 * time.Second,
			ShutdownTimeout:    200 * time.Millisecond,
			MaxHeaderBytes:     1 << 20,
			MaxBodyBytes:       1 << 20,
			MaxResponseBytes:   1 << 20,
			RateLimit:          config.RateLimitConfig{Requests: 1000, Window: time.Minute},
		},
		BFF: config.BFFConfig{
			TimeWindow:       2 * time.Minute,
			NonceRetention:   4 * time.Minute,
			EncryptionKeyRef: "env:BOOTSTRAP_TEST_BFF_ENC",
			SignatureKeyRef:  "env:BOOTSTRAP_TEST_BFF_SIG",
			EncryptionKeyID:  "enc-test-active",
			SigningKeyID:     "sig-test-active",
		},
		MySQL: config.MySQLConfig{
			Name:    "admin",
			DSNRef:  "env:BOOTSTRAP_TEST_MYSQL_DSN",
			Timeout: time.Second,
		},
		Redis: config.RedisConfig{
			Name:    "admin",
			Addr:    "127.0.0.1:16379",
			Timeout: time.Second,
		},
		Session: config.SessionConfig{
			ProtectionKeyID:  "session-protection-test",
			ProtectionKeyRef: "env:BOOTSTRAP_TEST_SESSION_KEY",
		},
		Runtime: config.RuntimeConfig{
			InstanceID: "bootstrap-test-instance",
			Review: config.ReviewRuntimeConfig{
				LeaseDuration:     5*time.Minute + 3*time.Second,
				DueAfter:          time.Minute,
				PersistenceBudget: 5 * time.Millisecond,
				Interval:          30 * time.Second,
			},
			Security: config.SecurityRuntimeConfig{
				RecoveryInterval: time.Hour,
				WriterID:         "bootstrap-test-writer",
				InstanceIDs:      []string{"bootstrap-test-instance"},
			},
		},
		Admin: map[string]any{
			"feishu": map[string]any{
				"tenant_key":             _bootstrapTestTenant,
				"app_id":                 "cli_bootstrap_test",
				"app_secret_ref":         "env:BOOTSTRAP_TEST_FEISHU_APP_SECRET",
				"verification_token_ref": "env:BOOTSTRAP_TEST_FEISHU_VERIFICATION",
				"encrypt_key_ref":        "env:BOOTSTRAP_TEST_FEISHU_ENCRYPT",
			},
			"review": map[string]any{
				"batch_size":     100,
				"batch_timeout":  "5m2s",
				"query_timeout":  "1s",
				"retry_limit":    2,
				"retry_interval": "0s",
				"budget":         "7m",
			},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("测试配置 Validate() error = %v", err)
	}
	if err := cfg.ValidateRuntime(); err != nil {
		t.Fatalf("测试配置 ValidateRuntime() error = %v", err)
	}
	return cfg
}

// newBootstrapTestListeners 绑定两个仅回环的临时端口，避免真实外部网络参与。
func newBootstrapTestListeners(t *testing.T) *Listeners {
	t.Helper()
	bff, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听测试 BFF 端口失败: %v", err)
	}
	callback, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		// 第二个监听失败时释放第一个测试监听器；关闭失败不影响测试结论。
		_ = bff.Close()
		t.Fatalf("监听测试飞书回调端口失败: %v", err)
	}
	t.Cleanup(func() {
		// 成功 Build 后监听器归应用所有；这里只做兜底释放，重复关闭错误可忽略。
		_ = bff.Close()
		// 重复关闭回调监听器不影响测试结果，故有意忽略错误。
		_ = callback.Close()
	})
	return &Listeners{BFF: bff, Callback: callback}
}

// newBootstrapTestOptions 返回默认使用进程内替身的 Build 输入；工厂仅在 Start 时被调用。
func newBootstrapTestOptions(t *testing.T) (BuildOptions, *bootstrapTestClock) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	clock := newBootstrapTestClock(mustBootstrapTestTime(t))
	return BuildOptions{
		Config:       newBootstrapTestConfig(t),
		Logger:       bootstrapTestLogger(),
		Clock:        clock,
		Listeners:    newBootstrapTestListeners(t),
		DBFactory:    func() database.IClient { return &bootstrapTestDBClient{} },
		RedisFactory: func() redispool.IClient { return miniredisadapter.New() },
	}, clock
}

func mustBootstrapTestTime(t *testing.T) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, _bootstrapTestNow)
	if err != nil {
		t.Fatalf("解析测试时钟失败: %v", err)
	}
	return parsed
}

// bootstrapTestDBClient 是只在进程内响应 Init/Close 的数据库客户端。
type bootstrapTestDBClient struct {
	mu         sync.Mutex
	initCalls  int
	closeCalls int
}

var _ database.IClient = (*bootstrapTestDBClient)(nil)

// Init 记录初始化调用并返回成功。
func (c *bootstrapTestDBClient) Init(context.Context, *database.Config) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initCalls++
	return nil
}

// Check 返回成功，表示测试连接就绪。
func (c *bootstrapTestDBClient) Check(context.Context) error { return nil }

// Close 记录关闭调用并返回成功。
func (c *bootstrapTestDBClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeCalls++
	return nil
}

// DB 返回空 GORM 句柄；生命周期测试使用独立事务替身而不访问真实数据库。
func (c *bootstrapTestDBClient) DB() *gorm.DB { return nil }

func bootstrapTestRequireUErrorCode[T ~int32](t *testing.T, err error, want T) {
	t.Helper()
	if err == nil {
		t.Fatalf("错误 got nil; want *uerror.UError code %v", want)
	}
	var coded *uerror.UError
	if !errors.As(err, &coded) {
		t.Fatalf("错误类型 got %T (%v); want *uerror.UError code %v", err, err, want)
	}
	if coded.GetCode() != int32(want) {
		t.Fatalf("错误码 got %d; want %d; err = %v", coded.GetCode(), int32(want), err)
	}
}

// Test_Build_ValidatesConfiguration 验证 Build 对配置、密钥材料与缺口的快速失败。
func Test_Build_ValidatesConfiguration(t *testing.T) {
	t.Run("[BR-23/AC-60] 空配置对象被拒绝且不产出应用", func(t *testing.T) {
		options, _ := newBootstrapTestOptions(t)
		options.Config = nil
		app, err := Build(context.Background(), options)
		if app != nil || err == nil {
			t.Fatalf("Build(nil config) = (%v, %v); want (nil, 错误)", app, err)
		}
		bootstrapTestRequireUErrorCode(t, err, packet.ErrorCode_UNKNOWN)
	})

	t.Run("[BR-23/AC-60] 仓库样例显式补齐合成 Q-10 参数后可完成装配", func(t *testing.T) {
		t.Setenv("ADMIN_BACKEND_MYSQL_DSN", "admin-user:admin-pass@tcp(127.0.0.1:3306)/admin?parseTime=true")
		t.Setenv("ADMIN_BACKEND_BFF_ENCRYPTION_KEY", strings.Repeat("e", 32))
		t.Setenv("ADMIN_BACKEND_BFF_SIGNATURE_KEY", strings.Repeat("s", 40))
		t.Setenv("ADMIN_BACKEND_REDIS_PASSWORD", "synthetic-redis-password")
		t.Setenv("ADMIN_BACKEND_FEISHU_APP_SECRET", "bootstrap-test-app-secret")
		t.Setenv("ADMIN_BACKEND_FEISHU_VERIFICATION_TOKEN", "bootstrap-test-verification-token")
		t.Setenv("ADMIN_BACKEND_FEISHU_ENCRYPT_KEY", "bootstrap-test-encrypt-key")
		t.Setenv("ADMIN_BACKEND_SESSION_PROTECTION_KEY", strings.Repeat("p", 32))
		cfg, err := config.Load(filepath.Join("..", "..", "configs", "local", "config.example.yaml"))
		if err != nil {
			t.Fatalf("加载仓库样例失败: %v", err)
		}
		certFile, keyFile, _ := writeBootstrapTestCertificate(t)
		cfg.HTTP.TLS.CertFile = certFile
		cfg.HTTP.TLS.KeyFile = keyFile
		options := BuildOptions{
			Config:       cfg,
			Logger:       bootstrapTestLogger(),
			Clock:        newBootstrapTestClock(mustBootstrapTestTime(t)),
			Listeners:    newBootstrapTestListeners(t),
			DBFactory:    func() database.IClient { return &bootstrapTestDBClient{} },
			RedisFactory: func() redispool.IClient { return miniredisadapter.New() },
		}
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build(example config) error = %v", err)
		}
		if app == nil {
			t.Fatal("Build(example config) app = nil; want 已装配应用")
		}
		if len(app.componentNames) != 6 {
			t.Fatalf("Build(example config) 组件数 got %v; want 6 个显式组件", app.componentNames)
		}
	})

	cases := []struct {
		name      string
		mutate    func(cfg *config.Config)
		env       map[string]string
		wantField string
	}{
		{
			name:      "缺失 Q-10 运行参数",
			mutate:    func(cfg *config.Config) { cfg.Runtime = config.RuntimeConfig{} },
			wantField: "runtime.instance_id",
		},
		{
			name:      "独立回调监听地址缺失",
			mutate:    func(cfg *config.Config) { cfg.HTTP.CallbackListenAddr = "" },
			wantField: "http.callback_listen_addr",
		},
		{
			name:      "独立回调路径缺失",
			mutate:    func(cfg *config.Config) { cfg.HTTP.FeishuCallbackPath = "" },
			wantField: "http.feishu_callback_path",
		},
		{
			name:      "回调路径包含参数通配",
			mutate:    func(cfg *config.Config) { cfg.HTTP.FeishuCallbackPath = "/feishu/:id" },
			wantField: "http.feishu_callback_path",
		},
		{
			name: "两个入口复用同一监听地址",
			mutate: func(cfg *config.Config) {
				cfg.HTTP.CallbackListenAddr = cfg.HTTP.ListenAddr
			},
			wantField: "http.callback_listen_addr",
		},
		{
			name:      "Nonce 保留期低于冻结下界",
			mutate:    func(cfg *config.Config) { cfg.BFF.NonceRetention = 3 * time.Minute },
			wantField: "bff.nonce_retention",
		},
		{
			name:      "BFF 活跃签名密钥标识缺失",
			mutate:    func(cfg *config.Config) { cfg.BFF.SigningKeyID = "" },
			wantField: "bff.signing_key_id",
		},
		{
			name:      "BFF 活跃加密密钥标识缺失",
			mutate:    func(cfg *config.Config) { cfg.BFF.EncryptionKeyID = "" },
			wantField: "bff.encryption_key_id",
		},
		{
			name:      "会话保护密钥标识缺失",
			mutate:    func(cfg *config.Config) { cfg.Session.ProtectionKeyID = "" },
			wantField: "session.protection_key_id",
		},
		{
			name:      "签名密钥环境变量为空",
			env:       map[string]string{"BOOTSTRAP_TEST_BFF_SIG": ""},
			wantField: "bff.signature_key_ref",
		},
		{
			name:      "加密密钥长度不符合 AES-256",
			env:       map[string]string{"BOOTSTRAP_TEST_BFF_ENC": "too-short"},
			wantField: "密钥长度必须为 32 字节",
		},
		{
			name:      "会话保护密钥长度不符合 AES-256",
			env:       map[string]string{"BOOTSTRAP_TEST_SESSION_KEY": "too-short"},
			wantField: "保护密钥长度",
		},
	}
	for _, testCase := range cases {
		t.Run("[BR-23/AC-60] "+testCase.name, func(t *testing.T) {
			options, _ := newBootstrapTestOptions(t)
			for key, value := range testCase.env {
				t.Setenv(key, value)
			}
			if testCase.mutate != nil {
				testCase.mutate(options.Config)
			}
			app, err := Build(context.Background(), options)
			if app != nil || err == nil {
				t.Fatalf("Build() = (%v, %v); want (nil, 错误)", app, err)
			}
			bootstrapTestRequireUErrorCode(t, err, packet.ErrorCode_UNKNOWN)
			if !strings.Contains(err.Error(), testCase.wantField) {
				t.Errorf("Build() error = %q; want 包含 %q", err.Error(), testCase.wantField)
			}
		})
	}
}

// Test_Build_ExplicitComponentOrder 验证成功装配的显式依赖图与 BFF 保护注入。
func Test_Build_ExplicitComponentOrder(t *testing.T) {
	t.Run("[BR-23/AC-60] 成功 Build 显式注册基础设施→模块→恢复→两个传输", func(t *testing.T) {
		options, _ := newBootstrapTestOptions(t)
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		want := []string{
			_COMPONENT_MYSQL,
			_COMPONENT_REDIS,
			_COMPONENT_MODULE,
			_COMPONENT_SECURITY_RECOVERY,
			_COMPONENT_TRANSPORT_BFF,
			_COMPONENT_TRANSPORT_FEISHU,
		}
		if !slices.Equal(app.componentNames, want) {
			t.Fatalf("组件注册顺序 got %v; want %v", app.componentNames, want)
		}
		if app.BFFHandler() == nil || app.FeishuHandler() == nil || app.Module() == nil {
			t.Fatalf("Build() 缺少入口或模块: bff=%v feishu=%v module=%v",
				app.BFFHandler(), app.FeishuHandler(), app.Module())
		}
		if app.bffEngine == app.feishuEngine {
			t.Fatal("BFF 与飞书回调共享了同一路由引擎; want 两个独立路由集")
		}
	})

	t.Run("[BR-20/AC-54] BFF 入口经注入的 v1 管线拒绝未签名请求且不暴露业务结果", func(t *testing.T) {
		options, _ := newBootstrapTestOptions(t)
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, admin.BFFBasePath+"/login", strings.NewReader(`{"code":"synthetic"}`))
		request.Header.Set("Content-Type", "application/json")
		app.BFFHandler().ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("未签名 BFF 请求状态码 got %d; want %d; body=%s", recorder.Code, http.StatusBadRequest, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), "access_token") {
			t.Fatalf("未签名请求响应泄漏业务字段: %s", recorder.Body.String())
		}
		if recorder.Header().Get("X-Trace-Id") == "" {
			t.Error("BFF 响应缺少 X-Trace-Id; want 中间件已接管请求")
		}
	})
}

// Test_Build_ProductionAdapters 验证本任务新增的生产适配器在进程内可观察。
func Test_Build_ProductionAdapters(t *testing.T) {
	t.Run("[BR-19/AC-52] 刷新结果保护器按密钥标识封装与解封并拒绝损坏密文", func(t *testing.T) {
		key := bytes.Repeat([]byte{0x7a}, _REFRESH_PROTECTION_KEY_BYTES)
		protector, err := newRefreshResultProtector("key-a", []refreshProtectorKey{{ID: "key-a", Secret: key}})
		if err != nil {
			t.Fatalf("newRefreshResultProtector() error = %v", err)
		}
		plaintext := []byte(`{"refresh_token":"synthetic-refresh-token"}`)
		keyID, ciphertext, err := protector.Seal(context.Background(), plaintext)
		if err != nil {
			t.Fatalf("Seal() error = %v", err)
		}
		if keyID != "key-a" {
			t.Fatalf("Seal() keyID got %q; want %q", keyID, "key-a")
		}
		if bytes.Contains(ciphertext, plaintext) {
			t.Fatalf("Seal() 密文包含明文; got %x", ciphertext)
		}
		got, err := protector.Unseal(context.Background(), keyID, ciphertext)
		if err != nil {
			t.Fatalf("Unseal() error = %v", err)
		}
		if !bytes.Equal(got, plaintext) {
			t.Fatalf("Unseal() got %q; want %q", got, plaintext)
		}
		if _, err := protector.Unseal(context.Background(), "unknown", ciphertext); err == nil {
			t.Fatal("Unseal(unknown key id) error = nil; want 拒绝")
		}
		tampered := append([]byte(nil), ciphertext...)
		tampered[len(tampered)-1] ^= 0xff
		if _, err := protector.Unseal(context.Background(), keyID, tampered); err == nil {
			t.Fatal("Unseal(tampered ciphertext) error = nil; want 拒绝")
		}
		if _, err := newRefreshResultProtector("key-a", []refreshProtectorKey{{ID: "key-a", Secret: make([]byte, 31)}}); err == nil {
			t.Fatal("31 字节保护密钥 error = nil; want 拒绝")
		}
		if _, err := newRefreshResultProtector("key-b", []refreshProtectorKey{{ID: "key-a", Secret: key}}); err == nil {
			t.Fatal("活跃密钥不在环中 error = nil; want 拒绝")
		}
	})

	t.Run("[BR-22/AC-58] 固定窗口限流器按注入时钟与键独立判定", func(t *testing.T) {
		clock := newBootstrapTestClock(mustBootstrapTestTime(t))
		limiter, err := newFixedWindowRateLimiter(2, time.Minute, clock)
		if err != nil {
			t.Fatalf("newFixedWindowRateLimiter() error = %v", err)
		}
		for attempt := 1; attempt <= 2; attempt++ {
			allowed, err := limiter.Allow(context.Background(), "ip-a")
			if err != nil || !allowed {
				t.Fatalf("第 %d 次 Allow(ip-a) = (%v, %v); want (true, nil)", attempt, allowed, err)
			}
		}
		if allowed, err := limiter.Allow(context.Background(), "ip-a"); err != nil || allowed {
			t.Fatalf("超额 Allow(ip-a) = (%v, %v); want (false, nil)", allowed, err)
		}
		if allowed, err := limiter.Allow(context.Background(), "ip-b"); err != nil || !allowed {
			t.Fatalf("Allow(ip-b) = (%v, %v); want (true, nil)", allowed, err)
		}
		clock.Advance(time.Minute)
		if allowed, err := limiter.Allow(context.Background(), "ip-a"); err != nil || !allowed {
			t.Fatalf("下一窗口 Allow(ip-a) = (%v, %v); want (true, nil)", allowed, err)
		}
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		if allowed, err := limiter.Allow(canceled, "ip-c"); allowed || err == nil {
			t.Fatalf("已取消上下文 Allow() = (%v, %v); want (false, 错误)", allowed, err)
		}
		for _, invalid := range []struct {
			name     string
			requests int
			window   time.Duration
			clock    middleware.IClock
		}{
			{name: "请求数为零", requests: 0, window: time.Minute, clock: clock},
			{name: "窗口为零", requests: 1, window: 0, clock: clock},
			{name: "时钟为空", requests: 1, window: time.Minute, clock: nil},
		} {
			if _, err := newFixedWindowRateLimiter(invalid.requests, invalid.window, invalid.clock); err == nil {
				t.Errorf("newFixedWindowRateLimiter(%s) error = nil; want 拒绝", invalid.name)
			}
		}
	})

	t.Run("[BR-22/AC-58] 窗口表满 4096 键后窗口推进清理过期键并准入新键", func(t *testing.T) {
		clock := newBootstrapTestClock(mustBootstrapTestTime(t))
		limiter, err := newFixedWindowRateLimiter(2, time.Minute, clock)
		if err != nil {
			t.Fatalf("newFixedWindowRateLimiter() error = %v", err)
		}
		ctx := context.Background()
		for index := 0; index < _RATE_LIMIT_MAX_ENTRIES; index++ {
			key := "fill-" + strconv.Itoa(index)
			allowed, allowErr := limiter.Allow(ctx, key)
			if allowErr != nil || !allowed {
				t.Fatalf("填满窗口表 Allow(%s) = (%v, %v); want (true, nil)", key, allowed, allowErr)
			}
		}
		if allowed, allowErr := limiter.Allow(ctx, "fill-0"); allowErr != nil || !allowed {
			t.Fatalf("已跟踪键本窗口第二次 Allow(fill-0) = (%v, %v); want (true, nil)", allowed, allowErr)
		}
		if allowed, allowErr := limiter.Allow(ctx, "fill-0"); allowErr != nil || allowed {
			t.Fatalf("已跟踪键超出配额 Allow(fill-0) = (%v, %v); want (false, nil)", allowed, allowErr)
		}
		if allowed, allowErr := limiter.Allow(ctx, "new-key"); allowed || allowErr == nil {
			t.Fatalf("满窗口新键 Allow(new-key) = (%v, %v); want (false, 容量拒绝)", allowed, allowErr)
		}
		clock.Advance(time.Minute)
		if allowed, allowErr := limiter.Allow(ctx, "new-key"); allowErr != nil || !allowed {
			t.Fatalf("窗口推进后 Allow(new-key) = (%v, %v); want (true, nil)", allowed, allowErr)
		}
		if allowed, allowErr := limiter.Allow(ctx, "new-key"); allowErr != nil || !allowed {
			t.Fatalf("窗口推进后新键第二次 Allow(new-key) = (%v, %v); want (true, nil)", allowed, allowErr)
		}
		if allowed, allowErr := limiter.Allow(ctx, "new-key"); allowErr != nil || allowed {
			t.Fatalf("窗口推进后新键超出配额 Allow(new-key) = (%v, %v); want (false, nil)", allowed, allowErr)
		}
	})

	t.Run("[BR-19/AC-50] Redis Nonce 屏障原子占用并要求可信写端代次证据", func(t *testing.T) {
		server := miniredisv2.RunT(t)
		pool := redispool.NewRedisPool(goredis.New)
		ctx := context.Background()
		if err := pool.Init(ctx, &redispool.Config{DbName: "barrier", Addr: server.Addr(), Timeout: time.Second}); err != nil {
			t.Fatalf("Redis 连接池 Init() error = %v", err)
		}
		defer func() {
			if err := pool.Close(); err != nil {
				t.Errorf("Redis 连接池 Close() error = %v", err)
			}
		}()
		clock := newBootstrapTestClock(time.Unix(1700000000, 0).UTC())
		barrier, err := newRedisNonceBarrier(pool, "barrier", clock)
		if err != nil {
			t.Fatalf("newRedisNonceBarrier() error = %v", err)
		}
		claim := middleware.NonceClaim{
			Scope:     middleware.BFFV1Scope,
			Nonce:     "nonce-one",
			ExpiresAt: clock.Now().Add(4 * time.Minute),
		}
		if _, err := barrier.Claim(ctx, claim); err == nil {
			t.Fatal("缺失写端代次证据时 Claim() error = nil; want 拒绝")
		}
		if _, err := barrier.Claim(ctx, claim); err == nil {
			t.Fatal("证据缺失的 Claim() 不应占用 Nonce; got 第二次仍被接受")
		}
		if err := barrier.PublishWriterGeneration(ctx, 0); err != nil {
			t.Fatalf("PublishWriterGeneration() error = %v", err)
		}
		receipt, err := barrier.Claim(ctx, claim)
		if err != nil {
			t.Fatalf("Claim() error = %v", err)
		}
		if receipt.WriterGeneration != "0" || len(receipt.Evidence) == 0 ||
			receipt.Scope != claim.Scope || receipt.Nonce != claim.Nonce ||
			!receipt.ExpiresAt.Equal(claim.ExpiresAt) {
			t.Fatalf("Claim() 回执 = %+v; want 写入代次 0 与完整上下文", receipt)
		}
		if _, err := barrier.Claim(ctx, claim); err == nil {
			t.Fatal("同一 Nonce 重复 Claim() error = nil; want 拒绝")
		}
		otherScope := claim
		otherScope.Scope = "other/scope"
		if _, err := barrier.Claim(ctx, otherScope); err != nil {
			t.Fatalf("不同作用域同 Nonce Claim() error = %v", err)
		}

		concurrent := middleware.NonceClaim{
			Scope:     middleware.BFFV1Scope,
			Nonce:     "nonce-concurrent",
			ExpiresAt: clock.Now().Add(4 * time.Minute),
		}
		results := make(chan error, 8)
		var waitGroup sync.WaitGroup
		for index := 0; index < 8; index++ {
			waitGroup.Add(1)
			go func() {
				defer waitGroup.Done()
				_, claimErr := barrier.Claim(ctx, concurrent)
				results <- claimErr
			}()
		}
		waitGroup.Wait()
		close(results)
		successes := 0
		for claimErr := range results {
			if claimErr == nil {
				successes++
			}
		}
		if successes != 1 {
			t.Fatalf("并发 Claim() 成功数 got %d; want 1", successes)
		}

		clock.Advance(4*time.Minute + time.Second)
		server.FastForward(4*time.Minute + time.Second)
		fresh := middleware.NonceClaim{
			Scope:     middleware.BFFV1Scope,
			Nonce:     "nonce-one",
			ExpiresAt: clock.Now().Add(4 * time.Minute),
		}
		if _, err := barrier.Claim(ctx, fresh); err != nil {
			t.Fatalf("保留期过期后 Claim() error = %v", err)
		}
		client := pool.Get("barrier")
		if client == nil {
			t.Fatal("Redis 测试连接缺失")
		}
		if err := client.Set(ctx, client.GetRealKey(_WRITER_GENERATION_KEY), "not-decimal", 0); err != nil {
			t.Fatalf("写入非法代次证据失败: %v", err)
		}
		badMarker := middleware.NonceClaim{
			Scope:     middleware.BFFV1Scope,
			Nonce:     "nonce-invalid-marker",
			ExpiresAt: clock.Now().Add(4 * time.Minute),
		}
		if _, err := barrier.Claim(ctx, badMarker); err == nil {
			t.Fatal("写端代次非十进制时 Claim() error = nil; want 拒绝")
		}
		if err := barrier.PublishWriterGeneration(ctx, 7); err != nil {
			t.Fatalf("PublishWriterGeneration(7) error = %v", err)
		}
		receipt, err = barrier.Claim(ctx, badMarker)
		if err != nil {
			t.Fatalf("非法证据被拒后同 Nonce Claim() error = %v; want 可重新尝试", err)
		}
		if receipt.WriterGeneration != "7" {
			t.Fatalf("Claim() WriterGeneration got %q; want %q", receipt.WriterGeneration, "7")
		}
	})

	t.Run("[BR-19/AC-50] 会话告警经结构化日志记录且不含凭证", func(t *testing.T) {
		var buffer bytes.Buffer
		sink := newLogSessionAlertSink(slog.New(slog.NewTextHandler(&buffer, nil)))
		sink.RecordSessionAlert(context.Background(), admin.SessionSecurityAlert{
			Kind:             admin.SessionAlertRefreshReuse,
			TenantKey:        _bootstrapTestTenant,
			SessionID:        "session-test",
			RefreshAttemptID: "attempt-test",
			OccurredAt:       time.Unix(1700000000, 0).UTC(),
		})
		logged := buffer.String()
		for _, want := range []string{"会话安全告警", string(admin.SessionAlertRefreshReuse), "session-test", "attempt-test"} {
			if !strings.Contains(logged, want) {
				t.Errorf("会话告警日志 = %q; want 包含 %q", logged, want)
			}
		}
		if strings.Contains(strings.ToLower(logged), "token") {
			t.Errorf("会话告警日志包含 token 字样: %q", logged)
		}
	})
}

// bootstrapTestEventLog 记录包装组件的启停顺序。
type bootstrapTestEventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *bootstrapTestEventLog) add(event string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *bootstrapTestEventLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// bootstrapTestWrappedComponent 记录启停并可按用例注入启动失败或阻塞停止。
type bootstrapTestWrappedComponent struct {
	name      string
	inner     lifecycle.IComponent
	log       *bootstrapTestEventLog
	startErr  error
	block     chan struct{}
	unblocked chan struct{}
}

var _ lifecycle.IComponent = (*bootstrapTestWrappedComponent)(nil)

// Start 记录启动事件并按用例配置注入启动失败或委托内部组件启动。
func (c *bootstrapTestWrappedComponent) Start(ctx context.Context) error {
	c.log.add("start:" + c.name)
	if c.startErr != nil {
		return c.startErr
	}
	return c.inner.Start(ctx)
}

// Stop 记录停止事件并按用例配置阻塞或委托内部组件停止。
func (c *bootstrapTestWrappedComponent) Stop(ctx context.Context) error {
	c.log.add("stop:" + c.name)
	if c.block != nil {
		<-c.block
		err := c.inner.Stop(ctx)
		if c.unblocked != nil {
			close(c.unblocked)
		}
		return err
	}
	return c.inner.Stop(ctx)
}

// newBootstrapTestDecorator 构造组件包装钩子，可指定启动失败与停止阻塞的组件名。
func newBootstrapTestDecorator(
	log *bootstrapTestEventLog,
	failName string,
	blockName string,
	block chan struct{},
) (func(string, lifecycle.IComponent) lifecycle.IComponent, func() *bootstrapTestWrappedComponent) {
	var blocked *bootstrapTestWrappedComponent
	decorate := func(name string, inner lifecycle.IComponent) lifecycle.IComponent {
		wrapper := &bootstrapTestWrappedComponent{name: name, inner: inner, log: log}
		if name == failName {
			wrapper.startErr = uerror.New(packet.ErrorCode_UNKNOWN, "测试注入的组件启动失败: "+name)
		}
		if name == blockName {
			wrapper.block = block
			wrapper.unblocked = make(chan struct{})
			blocked = wrapper
		}
		return wrapper
	}
	return decorate, func() *bootstrapTestWrappedComponent { return blocked }
}

// Test_StartupRollback_Lifecycle 覆盖启动失败回滚、逆序关闭、重复停止与有界停机。
func Test_StartupRollback_Lifecycle(t *testing.T) {
	allStarts := []string{
		"start:" + _COMPONENT_MYSQL,
		"start:" + _COMPONENT_REDIS,
		"start:" + _COMPONENT_MODULE,
		"start:" + _COMPONENT_SECURITY_RECOVERY,
		"start:" + _COMPONENT_TRANSPORT_BFF,
		"start:" + _COMPONENT_TRANSPORT_FEISHU,
	}
	allStops := []string{
		"stop:" + _COMPONENT_TRANSPORT_FEISHU,
		"stop:" + _COMPONENT_TRANSPORT_BFF,
		"stop:" + _COMPONENT_SECURITY_RECOVERY,
		"stop:" + _COMPONENT_MODULE,
		"stop:" + _COMPONENT_REDIS,
		"stop:" + _COMPONENT_MYSQL,
	}

	t.Run("[BR-23/AC-60] 第 5 个组件启动失败时不再启动后续并按逆序回滚", func(t *testing.T) {
		options, clock := newBootstrapTestOptions(t)
		options.Opener = newBootstrapTestSecurityOpener(_bootstrapTestTenant, clock.Now(), 0, false)
		events := &bootstrapTestEventLog{}
		options.decorate, _ = newBootstrapTestDecorator(events, _COMPONENT_TRANSPORT_BFF, "", nil)
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		startErr := app.Start(context.Background())
		if startErr == nil {
			t.Fatal("Start() error = nil; want 注入的启动失败")
		}
		bootstrapTestRequireUErrorCode(t, startErr, packet.ErrorCode_UNKNOWN)
		want := append(append([]string{}, allStarts[:5]...),
			"stop:"+_COMPONENT_SECURITY_RECOVERY,
			"stop:"+_COMPONENT_MODULE,
			"stop:"+_COMPONENT_REDIS,
			"stop:"+_COMPONENT_MYSQL,
		)
		if got := events.snapshot(); !slices.Equal(got, want) {
			t.Fatalf("启动失败回滚顺序 got %v; want %v", got, want)
		}
		if err := app.Stop(context.Background()); err != nil {
			t.Fatalf("启动失败后重复 Stop() error = %v; want nil", err)
		}
		if got := events.snapshot(); !slices.Equal(got, want) {
			t.Fatalf("启动失败后重复 Stop() 不应再次释放: got %v; want %v", got, want)
		}
	})

	t.Run("[BR-23/AC-61] 正序启动、逆序关闭且重复停止不重复释放", func(t *testing.T) {
		options, clock := newBootstrapTestOptions(t)
		options.Opener = newBootstrapTestSecurityOpener(_bootstrapTestTenant, clock.Now(), 0, false)
		events := &bootstrapTestEventLog{}
		options.decorate, _ = newBootstrapTestDecorator(events, "", "", nil)
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		if err := app.Start(context.Background()); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		if got := events.snapshot(); !slices.Equal(got, allStarts) {
			t.Fatalf("启动顺序 got %v; want %v", got, allStarts)
		}
		if err := app.Stop(context.Background()); err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
		want := append(append([]string{}, allStarts...), allStops...)
		if got := events.snapshot(); !slices.Equal(got, want) {
			t.Fatalf("启停顺序 got %v; want %v", got, want)
		}
		if err := app.Stop(context.Background()); err != nil {
			t.Fatalf("重复 Stop() error = %v", err)
		}
		if got := events.snapshot(); !slices.Equal(got, want) {
			t.Fatalf("重复 Stop() 后事件 got %v; want 不变 %v", got, want)
		}
	})

	t.Run("[BR-23/AC-64] 停机受注入预算约束并在单组件超时后继续释放其他组件", func(t *testing.T) {
		options, clock := newBootstrapTestOptions(t)
		options.Opener = newBootstrapTestSecurityOpener(_bootstrapTestTenant, clock.Now(), 0, false)
		options.Config.HTTP.ShutdownTimeout = 30 * time.Millisecond
		events := &bootstrapTestEventLog{}
		block := make(chan struct{})
		decorate, getBlocked := newBootstrapTestDecorator(events, "", _COMPONENT_TRANSPORT_FEISHU, block)
		options.decorate = decorate
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		if err := app.Start(context.Background()); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		started := time.Now()
		stopErr := app.Stop(context.Background())
		elapsed := time.Since(started)
		close(block)
		if stopErr == nil {
			t.Fatal("Stop() error = nil; want 超时错误")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("Stop() 耗时 got %v; want 有界（<=2s）", elapsed)
		}
		blocked := getBlocked()
		if blocked == nil {
			t.Fatal("未捕获阻塞停止的组件包装")
		}
		select {
		case <-blocked.unblocked:
		case <-time.After(2 * time.Second):
			t.Fatal("解除阻塞后组件 Stop 未在期限内结束")
		}
		want := append(append([]string{}, allStarts...), allStops...)
		if got := events.snapshot(); !slices.Equal(got, want) {
			t.Fatalf("超时后仍应按逆序释放所有组件: got %v; want %v", got, want)
		}
	})

}

// Test_RouteIsolation_BFFAndFeishu 验证两个独立路由集只暴露各自入口。
func Test_RouteIsolation_BFFAndFeishu(t *testing.T) {
	t.Run("[BR-20/BR-21/AC-56] BFF 与飞书路由集互相隔离", func(t *testing.T) {
		options, _ := newBootstrapTestOptions(t)
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		callbackPath := options.Config.HTTP.FeishuCallbackPath
		bffRoutes := app.bffEngine.Routes()
		feishuRoutes := app.feishuEngine.Routes()
		if len(bffRoutes) != len(admin.BFFRoutePermissions()) {
			t.Fatalf("BFF 路由数 got %d; want %d", len(bffRoutes), len(admin.BFFRoutePermissions()))
		}
		for _, route := range bffRoutes {
			if !strings.HasPrefix(route.Path, admin.BFFBasePath+"/") {
				t.Errorf("BFF 路由 %s %s 不在 %s 下", route.Method, route.Path, admin.BFFBasePath)
			}
			if route.Path == callbackPath {
				t.Errorf("BFF 路由集包含飞书回调路径 %s", callbackPath)
			}
		}
		if len(feishuRoutes) != 1 {
			t.Fatalf("飞书路由数 got %d; want 1: %+v", len(feishuRoutes), feishuRoutes)
		}
		if feishuRoutes[0].Method != http.MethodPost || feishuRoutes[0].Path != callbackPath {
			t.Fatalf("飞书路由 got %s %s; want POST %s", feishuRoutes[0].Method, feishuRoutes[0].Path, callbackPath)
		}
		feishuRecorder := httptest.NewRecorder()
		app.FeishuHandler().ServeHTTP(feishuRecorder,
			httptest.NewRequest(http.MethodPost, admin.BFFBasePath+"/login", strings.NewReader(`{}`)))
		if feishuRecorder.Code != http.StatusNotFound {
			t.Fatalf("飞书入口访问 BFF 路由状态码 got %d; want 404; body=%s",
				feishuRecorder.Code, feishuRecorder.Body.String())
		}
		bffRecorder := httptest.NewRecorder()
		app.BFFHandler().ServeHTTP(bffRecorder,
			httptest.NewRequest(http.MethodPost, callbackPath, strings.NewReader(`{}`)))
		if bffRecorder.Code == http.StatusOK {
			t.Fatalf("BFF 入口访问回调路径状态码 got 200; want 非成功拒绝; body=%s", bffRecorder.Body.String())
		}
		if strings.Contains(bffRecorder.Body.String(), "challenge") {
			t.Fatalf("BFF 入口响应包含飞书回调内容: %s", bffRecorder.Body.String())
		}
		getRecorder := httptest.NewRecorder()
		app.FeishuHandler().ServeHTTP(getRecorder,
			httptest.NewRequest(http.MethodGet, callbackPath, nil))
		if getRecorder.Code != http.StatusNotFound {
			t.Fatalf("飞书回调 GET 状态码 got %d; want 404（仅登记 POST）", getRecorder.Code)
		}
	})
}

// bootstrapTestSecurityOpener 是只需权威只读快照的安全门测试替身。
type bootstrapTestSecurityOpener struct {
	mu                sync.Mutex
	states            []*pb.AdminSecurityStateModel
	readTransactions  int
	writeTransactions int
}

var _ admin.ITenantTransactionOpener = (*bootstrapTestSecurityOpener)(nil)

func newBootstrapTestSecurityOpener(
	tenant string,
	now time.Time,
	generation uint64,
	closed bool,
) *bootstrapTestSecurityOpener {
	state := &pb.AdminSecurityStateModel{TenantKey: tenant, SecurityGeneration: generation}
	if closed {
		state.ClosedAt = now.Add(-time.Minute).UnixMicro()
	}
	return &bootstrapTestSecurityOpener{states: []*pb.AdminSecurityStateModel{state}}
}

// BeginTenantTransaction 记录并返回只读快照事务替身。
func (o *bootstrapTestSecurityOpener) BeginTenantTransaction(
	_ context.Context,
	readOnly bool,
) (admin.ITenantTransaction, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if readOnly {
		o.readTransactions++
	} else {
		o.writeTransactions++
	}
	return &bootstrapTestSecurityTx{opener: o}, nil
}

func (o *bootstrapTestSecurityOpener) writes() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.writeTransactions
}

func (o *bootstrapTestSecurityOpener) reads() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.readTransactions
}

// bootstrapTestSecurityTx 提供安全门恢复所需的最小只读权威快照。
type bootstrapTestSecurityTx struct {
	opener *bootstrapTestSecurityOpener
}

var _ admin.ITenantTransaction = (*bootstrapTestSecurityTx)(nil)

// LockTenant 接受租户锁请求但不执行真实数据库锁。
func (t *bootstrapTestSecurityTx) LockTenant(context.Context, string, time.Time) error {
	return nil
}

// ReadAuthoritative 返回当前替身安全状态对应的受控快照。
func (t *bootstrapTestSecurityTx) ReadAuthoritative(
	_ context.Context,
	tenant string,
	at time.Time,
) (*admin.AuthoritativeSnapshot, error) {
	t.opener.mu.Lock()
	defer t.opener.mu.Unlock()
	snapshot := &admin.AuthoritativeSnapshot{TenantKey: tenant, ReadAt: at}
	for _, state := range t.opener.states {
		copied := &pb.AdminSecurityStateModel{
			TenantKey:          state.TenantKey,
			SecurityGeneration: state.SecurityGeneration,
			ClosedAt:           state.ClosedAt,
			CreatedAt:          state.CreatedAt,
			UpdatedAt:          state.UpdatedAt,
		}
		snapshot.SecurityStates = append(snapshot.SecurityStates, copied)
	}
	return snapshot, nil
}

// AppendAudit 拒绝审计写入，确保证据恢复路径不产生审计副作用。
func (t *bootstrapTestSecurityTx) AppendAudit(context.Context, *pb.AdminAuditModel) error {
	return errors.New("测试替身不接受审计写入")
}

// Commit 表示事务提交成功。
func (t *bootstrapTestSecurityTx) Commit(context.Context) error { return nil }

// Rollback 表示事务回滚成功。
func (t *bootstrapTestSecurityTx) Rollback(context.Context) error { return nil }

var _ admin.IReviewWorkStore = (*bootstrapTestSecurityTx)(nil)

// ListReviewWorkItems 返回空工作项集合。
func (t *bootstrapTestSecurityTx) ListReviewWorkItems(
	context.Context,
	string,
) ([]*pb.AdminReviewWorkItemModel, error) {
	return nil, nil
}

// SaveReviewWorkItem 接收但不持久化复核工作项。
func (t *bootstrapTestSecurityTx) SaveReviewWorkItem(
	context.Context,
	*pb.AdminReviewWorkItemModel,
) error {
	return nil
}

// DeleteReviewWorkItem 接收但不持久化删除复核工作项。
func (t *bootstrapTestSecurityTx) DeleteReviewWorkItem(
	context.Context,
	string,
	string,
	pb.AdminReviewReason,
) error {
	return nil
}

// bootstrapTestIncompleteEvidence 返回空证据集合，触发不安全恢复的保守拒绝分支。
type bootstrapTestIncompleteEvidence struct{}

var _ admin.ISecurityEvidence = bootstrapTestIncompleteEvidence{}

// Prove 返回缺失证据集合，触发恢复评估的不完整拒绝分支。
func (bootstrapTestIncompleteEvidence) Prove(
	context.Context,
	string,
	[]admin.SecuritySubject,
) ([]*pb.AdminSecurityEvidenceModel, error) {
	return nil, nil
}

// Test_SecurityWiring_MTLSAndEvidence 验证条件 mTLS 与证据不全时的关闭告警。
func Test_SecurityWiring_MTLSAndEvidence(t *testing.T) {
	t.Run("[BR-20/BR-19] 未要求 mTLS 时 BFF 与回调均不校验客户端证书", func(t *testing.T) {
		options, _ := newBootstrapTestOptions(t)
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		if app.bffTLS.ClientAuth != tls.NoClientCert || app.bffTLS.ClientCAs != nil {
			t.Fatalf("BFF TLS ClientAuth=%v ClientCAs=%v; want NoClientCert 且无 CA",
				app.bffTLS.ClientAuth, app.bffTLS.ClientCAs)
		}
		if app.callbackTLS.ClientAuth != tls.NoClientCert {
			t.Fatalf("回调 TLS ClientAuth=%v; want NoClientCert", app.callbackTLS.ClientAuth)
		}
	})

	t.Run("[BR-20/AC-54] 显式要求 mTLS 且 CA 可解析时校验客户端身份，回调入口不继承该要求", func(t *testing.T) {
		options, _ := newBootstrapTestOptions(t)
		_, _, caFile := writeBootstrapTestCertificate(t)
		options.Config.BFF.MTLS.Required = true
		options.Config.BFF.MTLS.ClientCAFile = caFile
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		if app.bffTLS.ClientAuth != tls.RequireAndVerifyClientCert || app.bffTLS.ClientCAs == nil {
			t.Fatalf("BFF TLS ClientAuth=%v ClientCAs=%v; want RequireAndVerifyClientCert",
				app.bffTLS.ClientAuth, app.bffTLS.ClientCAs)
		}
		if app.callbackTLS.ClientAuth != tls.NoClientCert {
			t.Fatalf("回调 TLS ClientAuth=%v; want 不继承 BFF mTLS 要求", app.callbackTLS.ClientAuth)
		}
	})

	t.Run("[BR-20/AC-54] 强制 mTLS 但客户端 CA 不可读时装配失败", func(t *testing.T) {
		options, _ := newBootstrapTestOptions(t)
		options.Config.BFF.MTLS.Required = true
		options.Config.BFF.MTLS.ClientCAFile = filepath.Join(t.TempDir(), "missing-ca.pem")
		app, err := Build(context.Background(), options)
		if app != nil || err == nil {
			t.Fatalf("Build() = (%v, %v); want (nil, 错误)", app, err)
		}
		bootstrapTestRequireUErrorCode(t, err, packet.ErrorCode_UNKNOWN)
	})

	t.Run("[BR-19/AC-52] 安全门已关闭且无部署证据来源时保持关闭、告警并拒绝放行", func(t *testing.T) {
		options, clock := newBootstrapTestOptions(t)
		opener := newBootstrapTestSecurityOpener(_bootstrapTestTenant, clock.Now(), 1, true)
		options.Opener = opener
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		gate := app.Module().SecurityGate()
		if gate == nil {
			t.Fatal("Module.SecurityGate() = nil; want 已装配安全门")
		}
		result, err := gate.RecoverSecurity(context.Background(), buildSecuritySubjects(options.Config))
		if err != nil {
			t.Fatalf("RecoverSecurity() error = %v", err)
		}
		if result.Open || !result.Alert {
			t.Fatalf("RecoverSecurity() = %+v; want Open=false Alert=true", result)
		}
		if !containsSecurityReason(result.Reasons, admin.SecurityRecoverySourceUnavailable) {
			t.Fatalf("恢复原因 got %v; want 包含 %s", result.Reasons, admin.SecurityRecoverySourceUnavailable)
		}
		if got := opener.writes(); got != 0 {
			t.Fatalf("证据缺失时不安全恢复写事务数 got %d; want 0", got)
		}
		fence, admitErr := gate.Admit(context.Background(), admin.SecurityReceipt{
			Scope:            middleware.BFFV1Scope,
			Nonce:            "verified-nonce",
			ExpiresAt:        clock.Now().Add(time.Minute),
			WriterGeneration: 1,
			Evidence:         []byte("nonce-writer-proof"),
		})
		if admitErr == nil || fence != nil {
			t.Fatalf("证据不全时 Admit() = (%v, %v); want (nil, 错误)", fence, admitErr)
		}
		bootstrapTestRequireUErrorCode(t, admitErr, pb.ErrorCode_SECURITY_UNAVAILABLE)
		if got := opener.writes(); got != 0 {
			t.Fatalf("证据不全拒绝时不得产生写事务: got %d; want 0", got)
		}
		if opener.reads() == 0 {
			t.Fatal("RecoverSecurity/Admit 未读取权威快照; want MySQL 当前安全门判定")
		}
	})

	t.Run("[BR-19/AC-52] 部署证据不完整时保持关闭、告警且不写入证据", func(t *testing.T) {
		options, clock := newBootstrapTestOptions(t)
		opener := newBootstrapTestSecurityOpener(_bootstrapTestTenant, clock.Now(), 2, true)
		options.Opener = opener
		options.SecurityEvidence = bootstrapTestIncompleteEvidence{}
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		result, err := app.Module().SecurityGate().RecoverSecurity(
			context.Background(), buildSecuritySubjects(options.Config),
		)
		if err != nil {
			t.Fatalf("RecoverSecurity() error = %v", err)
		}
		if result.Open || !result.Alert {
			t.Fatalf("RecoverSecurity() = %+v; want Open=false Alert=true", result)
		}
		if !containsSecurityReason(result.Reasons, admin.SecurityRecoveryIncompleteEvidence) {
			t.Fatalf("恢复原因 got %v; want 包含 %s", result.Reasons, admin.SecurityRecoveryIncompleteEvidence)
		}
		if got := opener.writes(); got != 0 {
			t.Fatalf("证据不完整时写事务数 got %d; want 0", got)
		}
	})

	t.Run("[BR-20/AC-54] 真实 HTTPS 握手要求并校验客户端证书身份", func(t *testing.T) {
		serverCert, serverKey, caFile, clientCertFile, clientKeyFile := writeBootstrapTestMTLSCertificates(t)
		options, clock := newBootstrapTestOptions(t)
		options.Config.HTTP.TLS.CertFile = serverCert
		options.Config.HTTP.TLS.KeyFile = serverKey
		options.Config.BFF.MTLS.Required = true
		options.Config.BFF.MTLS.ClientCAFile = caFile
		options.Opener = newBootstrapTestSecurityOpener(_bootstrapTestTenant, clock.Now(), 0, false)
		app, err := Build(context.Background(), options)
		if err != nil {
			t.Fatalf("Build() error = %v", err)
		}
		if err := app.Start(context.Background()); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		stopped := false
		defer func() {
			if stopped {
				return
			}
			if stopErr := app.Stop(context.Background()); stopErr != nil {
				t.Errorf("Stop() error = %v", stopErr)
			}
		}()
		caPEM, err := os.ReadFile(caFile)
		if err != nil {
			t.Fatalf("读取测试 CA 失败: %v", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(caPEM) {
			t.Fatal("测试 CA 无法加入根证书池")
		}
		bffURL := "https://" + app.listeners.BFF.Addr().String() + admin.BFFBasePath + "/me"
		noCertTransport := &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    roots,
			MinVersion: tls.VersionTLS12,
		}}
		noCertClient := &http.Client{Transport: noCertTransport, Timeout: 3 * time.Second}
		if response, getErr := noCertClient.Get(bffURL); getErr == nil {
			closeBootstrapTestResponse(t, response)
			noCertTransport.CloseIdleConnections()
			t.Fatal("无客户端证书的 BFF HTTPS 请求 error = nil; want 握手被拒绝")
		}
		callbackURL := "https://" + app.listeners.Callback.Addr().String() + options.Config.HTTP.FeishuCallbackPath
		callbackRequest, err := http.NewRequest(http.MethodPost, callbackURL, strings.NewReader("{}"))
		if err != nil {
			t.Fatalf("构造回调测试请求失败: %v", err)
		}
		callbackResponse, err := noCertClient.Do(callbackRequest)
		if err != nil {
			noCertTransport.CloseIdleConnections()
			t.Fatalf("回调入口不应要求 BFF 客户端证书: %v", err)
		}
		status := callbackResponse.StatusCode
		closeBootstrapTestResponse(t, callbackResponse)
		noCertTransport.CloseIdleConnections()
		if status != http.StatusUnauthorized {
			t.Fatalf("无签名回调请求状态码 got %d; want %d", status, http.StatusUnauthorized)
		}
		clientCertificate, err := tls.LoadX509KeyPair(clientCertFile, clientKeyFile)
		if err != nil {
			t.Fatalf("加载测试客户端证书失败: %v", err)
		}
		certifiedTransport := &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:      roots,
			Certificates: []tls.Certificate{clientCertificate},
			MinVersion:   tls.VersionTLS12,
		}}
		certifiedClient := &http.Client{Transport: certifiedTransport, Timeout: 3 * time.Second}
		response, err := certifiedClient.Get(bffURL)
		if err != nil {
			certifiedTransport.CloseIdleConnections()
			t.Fatalf("可信客户端证书的 BFF HTTPS 请求失败: %v", err)
		}
		gotStatus := response.StatusCode
		closeBootstrapTestResponse(t, response)
		certifiedTransport.CloseIdleConnections()
		if gotStatus != http.StatusBadRequest {
			t.Fatalf("已认证客户端未签名 BFF 请求状态码 got %d; want %d", gotStatus, http.StatusBadRequest)
		}
		if err := app.Stop(context.Background()); err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
		stopped = true
	})
}

func containsSecurityReason(reasons []admin.SecurityRecoveryReason, want admin.SecurityRecoveryReason) bool {
	return slices.Contains(reasons, want)
}
