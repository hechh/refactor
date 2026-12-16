package transport

import (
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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platform-admin/framework/lifecycle"
	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const (
	_TEST_WAIT_TIMEOUT   = 5 * time.Second
	_TEST_CLIENT_TIMEOUT = 5 * time.Second
)

type testListener struct {
	net.Listener
	closed     chan struct{}
	closeOnce  sync.Once
	closeCalls atomic.Int32
}

func newTestListener(t *testing.T) *testListener {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听回环地址失败: %v", err)
	}
	return &testListener{Listener: listener, closed: make(chan struct{})}
}

// Close 先关闭底层监听器，再发出关闭信号并累计调用次数。
func (l *testListener) Close() error {
	l.closeCalls.Add(1)
	err := l.Listener.Close()
	l.closeOnce.Do(func() { close(l.closed) })
	return err
}

// CloseCount 返回底层 Close 被调用的累计次数。
func (l *testListener) CloseCount() int32 {
	return l.closeCalls.Load()
}

func newTestTLSConfig(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成测试私钥失败: %v", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		t.Fatalf("生成测试证书序列号失败: %v", err)
	}
	template := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{"localhost"},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("签发测试证书失败: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("编码测试私钥失败: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("加载测试证书失败: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatalf("追加测试根证书失败")
	}
	return &tls.Config{
		Certificates: []tls.Certificate{certificate},
		MinVersion:   tls.VersionTLS12,
	}, roots
}

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func validHTTPOptions(t *testing.T, handler http.Handler) (HTTPOptions, *testListener, *x509.CertPool) {
	t.Helper()
	listener := newTestListener(t)
	t.Cleanup(func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Logf("清理测试监听器失败: %v", err)
		}
	})
	tlsConfig, roots := newTestTLSConfig(t)
	return HTTPOptions{
		Listener:          listener,
		Handler:           handler,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: time.Second,
		ReadTimeout:       2 * time.Second,
		WriteTimeout:      2 * time.Second,
		IdleTimeout:       time.Second,
		MaxHeaderBytes:    1 << 20,
		Logger:            newTestLogger(),
	}, listener, roots
}

func newTestHTTPServer(t *testing.T, handler http.Handler) (*HTTPServer, *testListener, *http.Client) {
	t.Helper()
	options, listener, roots := validHTTPOptions(t, handler)
	server, err := NewHTTPServer(options)
	if err != nil {
		t.Fatalf("创建测试 HTTPS 传输失败: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := server.Stop(ctx); err != nil &&
			!errors.Is(err, context.DeadlineExceeded) &&
			!errors.Is(err, context.Canceled) {
			t.Logf("清理测试 HTTPS 传输: %v", err)
		}
	})
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    roots,
			ServerName: "localhost",
			MinVersion: tls.VersionTLS12,
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: _TEST_CLIENT_TIMEOUT}
	return server, listener, client
}

func waitForTestSignal(t *testing.T, signal <-chan struct{}, description string) bool {
	t.Helper()
	select {
	case <-signal:
		return true
	case <-time.After(_TEST_WAIT_TIMEOUT):
		t.Errorf("等待%s超时", description)
		return false
	}
}

func waitForTestError(t *testing.T, result <-chan error, description string) (error, bool) {
	t.Helper()
	select {
	case err := <-result:
		return err, true
	case <-time.After(_TEST_WAIT_TIMEOUT):
		t.Errorf("等待%s超时", description)
		return nil, false
	}
}

func requireUnknownTransportError(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil {
		t.Errorf("错误 got=nil want=<非空，包含 %q>", contains)
		return
	}
	var coded *uerror.UError
	if !errors.As(err, &coded) {
		t.Errorf("错误类型 got=%T want=*uerror.UError: %v", err, err)
		return
	}
	if got, want := coded.GetCode(), int32(packet.ErrorCode_UNKNOWN); got != want {
		t.Errorf("错误码 got=%d want=%d", got, want)
	}
	if !strings.Contains(err.Error(), contains) {
		t.Errorf("错误消息 got=%q 不包含 want=%q", err.Error(), contains)
	}
}

type requestResult struct {
	status int
	err    error
}

func startHTTPSRequest(
	t *testing.T,
	client *http.Client,
	listener net.Listener,
	path string,
) <-chan requestResult {
	t.Helper()
	result := make(chan requestResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		url := "https://" + listener.Addr().String() + path
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			result <- requestResult{err: err}
			return
		}
		response, err := client.Do(req)
		if err != nil {
			result <- requestResult{err: err}
			return
		}
		closeErr := response.Body.Close()
		result <- requestResult{status: response.StatusCode, err: closeErr}
	}()
	return result
}

func requireNewRequestRejected(t *testing.T, listener net.Listener) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", listener.Addr().String())
	if err == nil {
		closeErr := conn.Close()
		t.Errorf("停机后仍可建立新连接: closeErr=%v", closeErr)
	}
}

// Test_Start_ReadyServesHTTPS 覆盖 BR-23/AC-61 的启动就绪与 TLS 接入。
func Test_Start_ReadyServesHTTPS(t *testing.T) {
	t.Run("[BR-23/AC-61] 启动返回即可经 TLS 调用已注入处理器", func(t *testing.T) {
		var tlsSeen atomic.Bool
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tlsSeen.Store(r.TLS != nil)
			w.WriteHeader(http.StatusNoContent)
		})
		server, listener, client := newTestHTTPServer(t, handler)
		if err := server.Start(context.Background()); err != nil {
			t.Fatalf("启动 HTTPS 传输失败: %v", err)
		}
		result := <-startHTTPSRequest(t, client, listener, "/ready")
		if result.err != nil {
			t.Errorf("启动返回后的 HTTPS 请求失败: got=%v want=nil", result.err)
		}
		if result.status != http.StatusNoContent {
			t.Errorf("响应状态 got=%d want=%d", result.status, http.StatusNoContent)
		}
		if !tlsSeen.Load() {
			t.Errorf("请求未经过 TLS: r.TLS got=nil want=<非 nil>")
		}
		if err := server.Stop(context.Background()); err != nil {
			t.Errorf("停机结果 got=%v want=nil", err)
		}
		requireNewRequestRejected(t, listener)
	})
}

// Test_Start_RejectsInvalidOptions 覆盖 BR-23/AC-60 的 HTTPS 参数校验。
func Test_Start_RejectsInvalidOptions(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*HTTPOptions)
	}{
		{"[BR-23/AC-60] 未注入监听器时拒绝构造", func(o *HTTPOptions) { o.Listener = nil }},
		{"[BR-23/AC-60] 未注入处理器时拒绝构造", func(o *HTTPOptions) { o.Handler = nil }},
		{"[BR-23/AC-60] 未注入 TLS 配置时拒绝构造", func(o *HTTPOptions) { o.TLSConfig = nil }},
		{"[BR-23/AC-60] 读取请求头时限为零时拒绝构造", func(o *HTTPOptions) { o.ReadHeaderTimeout = 0 }},
		{"[BR-23/AC-60] 读取时限为零时拒绝构造", func(o *HTTPOptions) { o.ReadTimeout = 0 }},
		{"[BR-23/AC-60] 写入时限为零时拒绝构造", func(o *HTTPOptions) { o.WriteTimeout = 0 }},
		{"[BR-23/AC-60] 空闲时限为零时拒绝构造", func(o *HTTPOptions) { o.IdleTimeout = 0 }},
		{"[BR-23/AC-60] 读取时限为负时拒绝构造", func(o *HTTPOptions) { o.ReadTimeout = -time.Second }},
		{"[BR-23/AC-60] 请求头上限为零时拒绝构造", func(o *HTTPOptions) { o.MaxHeaderBytes = 0 }},
		{"[BR-23/AC-60] 请求头上限为负时拒绝构造", func(o *HTTPOptions) { o.MaxHeaderBytes = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options, _, _ := validHTTPOptions(t, http.NotFoundHandler())
			tc.mutate(&options)
			server, err := NewHTTPServer(options)
			if err == nil {
				t.Errorf("无效配置构造成功: server=%v want=<nil>", server)
				return
			}
			requireUnknownTransportError(t, err, "创建 HTTPS 传输失败")
			if server != nil {
				t.Errorf("构造失败仍返回服务 got=%v want=<nil>", server)
			}
		})
	}
}

// Test_Start_FailureReleasesResources 覆盖 BR-23/AC-60 的传输启动失败清理。
func Test_Start_FailureReleasesResources(t *testing.T) {
	t.Run("[BR-23/AC-60] TLS 配置缺少证书时启动失败并关闭监听器", func(t *testing.T) {
		options, listener, _ := validHTTPOptions(t, http.NotFoundHandler())
		options.TLSConfig.Certificates = nil
		server, err := NewHTTPServer(options)
		if err != nil {
			t.Fatalf("构造阶段不应吞掉 Start 的证书失败: %v", err)
		}
		err = server.Start(context.Background())
		if err == nil {
			t.Errorf("缺少服务端证书仍启动成功")
		} else {
			requireUnknownTransportError(t, err, "HTTPS")
		}
		requireListenerClosed(t, listener)
		if err := server.Start(context.Background()); err == nil {
			t.Errorf("启动失败后再次 Start 仍被接受")
		}
		if err := server.Stop(context.Background()); err != nil {
			t.Errorf("启动失败后的 Stop 结果 got=%v want=nil", err)
		}
	})

	t.Run("[BR-23/AC-60] 启动上下文已取消时释放监听器且不提供服务", func(t *testing.T) {
		options, listener, _ := validHTTPOptions(t, http.NotFoundHandler())
		server, err := NewHTTPServer(options)
		if err != nil {
			t.Fatalf("创建 HTTPS 传输失败: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err = server.Start(ctx)
		if err == nil {
			t.Errorf("已取消上下文启动返回 nil，期望错误")
		} else {
			if !errors.Is(err, context.Canceled) {
				t.Errorf("启动错误 got=%v want errors.Is context.Canceled", err)
			}
			requireUnknownTransportError(t, err, "启动 HTTPS 传输失败")
		}
		requireListenerClosed(t, listener)
		if err := server.Stop(context.Background()); err != nil {
			t.Errorf("启动失败后的 Stop 结果 got=%v want=nil", err)
		}
	})
}

func requireListenerClosed(t *testing.T, listener *testListener) {
	t.Helper()
	select {
	case <-listener.closed:
	default:
		t.Errorf("启动失败后监听器 Close 未被调用")
	}
	conn, err := listener.Accept()
	if err == nil {
		closeErr := conn.Close()
		t.Errorf("启动失败后监听器仍接受连接: closeErr=%v", closeErr)
		return
	}
	if !errors.Is(err, net.ErrClosed) {
		t.Errorf("监听器关闭后的 Accept 错误 got=%v want errors.Is net.ErrClosed", err)
	}
}

// Test_Start_SecondCallRejected 覆盖 BR-23/AC-60 的重复启动拒绝。
func Test_Start_SecondCallRejected(t *testing.T) {
	t.Run("[BR-23/AC-60] 已启动后再次启动被拒绝且原服务保持可用", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})
		server, listener, client := newTestHTTPServer(t, handler)
		if err := server.Start(context.Background()); err != nil {
			t.Fatalf("首次启动失败: %v", err)
		}
		err := server.Start(context.Background())
		if err == nil {
			t.Errorf("第二次 Start 返回 nil，期望状态错误")
		} else {
			requireUnknownTransportError(t, err, "启动 HTTPS 传输失败")
		}
		result := <-startHTTPSRequest(t, client, listener, "/still-ready")
		if result.err != nil || result.status != http.StatusNoContent {
			t.Errorf(
				"重复启动失败后原服务不可用: status=%d err=%v want status=%d err=nil",
				result.status,
				result.err,
				http.StatusNoContent,
			)
		}
		if err := server.Stop(context.Background()); err != nil {
			t.Errorf("停机结果 got=%v want=nil", err)
		}
	})
}

type dependencyComponent struct {
	start func(context.Context) error
	stop  func(context.Context) error
}

// Start 调用测试依赖注入的启动函数。
func (c dependencyComponent) Start(ctx context.Context) error {
	if c.start == nil {
		return nil
	}
	return c.start(ctx)
}

// Stop 调用测试依赖注入的停机函数。
func (c dependencyComponent) Stop(ctx context.Context) error {
	if c.stop == nil {
		return nil
	}
	return c.stop(ctx)
}

// Test_Drain_WaitsForInflightBeforeReleasingDependency 覆盖 BR-23/AC-61 的排空顺序。
func Test_Drain_WaitsForInflightBeforeReleasingDependency(t *testing.T) {
	t.Run("[BR-23/AC-61] 先停止接收新请求，排空在途请求后再逆序释放依赖", func(t *testing.T) {
		var dependencyReady atomic.Bool
		var dependencyStops atomic.Int32
		dependencyStopped := make(chan struct{})
		var dependencyStopOnce sync.Once
		dependency := dependencyComponent{
			start: func(context.Context) error {
				dependencyReady.Store(true)
				return nil
			},
			stop: func(context.Context) error {
				dependencyStops.Add(1)
				dependencyStopOnce.Do(func() { close(dependencyStopped) })
				return nil
			},
		}

		entered := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if !dependencyReady.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			close(entered)
			<-release
			w.WriteHeader(http.StatusNoContent)
		})
		server, listener, client := newTestHTTPServer(t, handler)
		manager := lifecycle.NewManager(2 * time.Second)
		if err := manager.Register(dependency); err != nil {
			t.Fatalf("注册依赖组件失败: %v", err)
		}
		if err := manager.Register(server); err != nil {
			t.Fatalf("注册传输组件失败: %v", err)
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatalf("启动托管组件失败: %v", err)
		}

		requestResult := startHTTPSRequest(t, client, listener, "/inflight")
		if !waitForTestSignal(t, entered, "在途请求进入处理器") {
			return
		}
		stopResult := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			stopResult <- manager.Stop(ctx)
		}()
		if !waitForTestSignal(t, listener.closed, "停机关闭监听器") {
			return
		}

		requireNewRequestRejected(t, listener)
		select {
		case <-dependencyStopped:
			t.Errorf("在途请求尚未完成时已经释放依赖")
		default:
		}
		select {
		case err := <-stopResult:
			t.Errorf("在途请求尚未完成时停机已经返回: got=%v want=<仍在等待>", err)
		default:
		}

		releaseOnce.Do(func() { close(release) })
		select {
		case res := <-requestResult:
			if res.err != nil || res.status != http.StatusNoContent {
				t.Errorf(
					"在途请求结果 status=%d err=%v want status=%d err=nil",
					res.status,
					res.err,
					http.StatusNoContent,
				)
			}
		case <-time.After(_TEST_WAIT_TIMEOUT):
			t.Errorf("等待在途请求完成超时")
			return
		}
		err, ok := waitForTestError(t, stopResult, "正常排空停机返回")
		if !ok {
			return
		}
		if err != nil {
			t.Errorf("正常排空停机结果 got=%v want=nil", err)
		}
		if !waitForTestSignal(t, dependencyStopped, "依赖组件释放") {
			return
		}
		if got := dependencyStops.Load(); got != 1 {
			t.Errorf("依赖组件停止调用次数 got=%d want=1", got)
		}
		if err := manager.Stop(context.Background()); err != nil {
			t.Errorf("重复停机结果 got=%v want=nil", err)
		}
		if got := dependencyStops.Load(); got != 1 {
			t.Errorf("重复停机后依赖组件停止调用次数 got=%d want=1", got)
		}
	})
}

// Test_Stop_IncompleteDrainReportsTimeoutOrCancel 覆盖 BR-23/AC-64 的未排空停机。
func Test_Stop_IncompleteDrainReportsTimeoutOrCancel(t *testing.T) {
	for _, tc := range []struct {
		name         string
		newContext   func() (context.Context, context.CancelFunc)
		cancelOnStop bool
		wantError    error
	}{
		{
			name: "[BR-23/AC-64] 停机时限到期时取消在途请求并报告排空未完成",
			newContext: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 100*time.Millisecond)
			},
			wantError: context.DeadlineExceeded,
		},
		{
			name: "[BR-23/AC-64] 停机上下文主动取消时关闭在途入口并报告未排空",
			newContext: func() (context.Context, context.CancelFunc) {
				return context.WithCancel(context.Background())
			},
			cancelOnStop: true,
			wantError:    context.Canceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered := make(chan struct{})
			requestCanceled := make(chan struct{})
			release := make(chan struct{})
			handlerExited := make(chan struct{})
			var releaseOnce sync.Once
			t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
			handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				close(entered)
				<-r.Context().Done()
				close(requestCanceled)
				<-release
				close(handlerExited)
			})
			server, listener, client := newTestHTTPServer(t, handler)
			if err := server.Start(context.Background()); err != nil {
				t.Fatalf("启动 HTTPS 传输失败: %v", err)
			}
			requestResult := startHTTPSRequest(t, client, listener, "/slow")
			if !waitForTestSignal(t, entered, "慢请求进入处理器") {
				return
			}

			stopCtx, stopCancel := tc.newContext()
			defer stopCancel()
			stopResult := make(chan error, 1)
			go func() { stopResult <- server.Stop(stopCtx) }()
			if tc.cancelOnStop {
				if !waitForTestSignal(t, listener.closed, "停机关闭监听器") {
					return
				}
				stopCancel()
			}
			err, ok := waitForTestError(t, stopResult, "未排空停机返回")
			if !ok {
				return
			}
			if err == nil || !errors.Is(err, tc.wantError) {
				t.Errorf("停机错误 got=%v want errors.Is %v", err, tc.wantError)
			}
			requireUnknownTransportError(t, err, "HTTPS 排空未完成")
			if !waitForTestSignal(t, requestCanceled, "在途请求上下文取消") {
				return
			}
			select {
			case <-handlerExited:
				t.Errorf("处理器在释放前已经退出，无法证明 Stop 未等待仍在运行的调用")
			default:
			}
			requireNewRequestRejected(t, listener)

			beforeClose := listener.CloseCount()
			secondErr := server.Stop(context.Background())
			afterClose := listener.CloseCount()
			if !errors.Is(secondErr, tc.wantError) {
				t.Errorf("重复停机结果 got=%v want errors.Is %v", secondErr, tc.wantError)
			}
			if afterClose != beforeClose {
				t.Errorf("重复停机再次关闭监听器: got=%d want=%d", afterClose, beforeClose)
			}

			releaseOnce.Do(func() { close(release) })
			if !waitForTestSignal(t, handlerExited, "处理器释放退出") {
				return
			}
			select {
			case res := <-requestResult:
				if res.err == nil {
					t.Errorf("被强制关闭的请求返回成功: status=%d want err!=nil", res.status)
				}
			case <-time.After(_TEST_WAIT_TIMEOUT):
				t.Errorf("等待被关闭请求返回超时")
			}
		})
	}
}

// Test_Stop_RepeatedAndBeforeStart 覆盖 BR-23/AC-61 的重复停机与未启动停机。
func Test_Stop_RepeatedAndBeforeStart(t *testing.T) {
	t.Run("[BR-23/AC-61] 正常停机后重复调用不再释放资源", func(t *testing.T) {
		server, listener, _ := newTestHTTPServer(t, http.NotFoundHandler())
		if err := server.Start(context.Background()); err != nil {
			t.Fatalf("启动 HTTPS 传输失败: %v", err)
		}
		if err := server.Stop(context.Background()); err != nil {
			t.Errorf("首次停机结果 got=%v want=nil", err)
		}
		before := listener.CloseCount()
		if err := server.Stop(context.Background()); err != nil {
			t.Errorf("重复停机结果 got=%v want=nil", err)
		}
		if after := listener.CloseCount(); after != before {
			t.Errorf("重复停机再次关闭监听器: got=%d want=%d", after, before)
		}
	})

	t.Run("[BR-23/AC-61] 启动前停机释放监听器并拒绝后续启动", func(t *testing.T) {
		server, listener, _ := newTestHTTPServer(t, http.NotFoundHandler())
		if err := server.Stop(context.Background()); err != nil {
			t.Errorf("启动前停机结果 got=%v want=nil", err)
		}
		select {
		case <-listener.closed:
		default:
			t.Errorf("启动前停机未关闭监听器")
		}
		before := listener.CloseCount()
		if err := server.Stop(context.Background()); err != nil {
			t.Errorf("启动前重复停机结果 got=%v want=nil", err)
		}
		if after := listener.CloseCount(); after != before {
			t.Errorf("启动前重复停机再次关闭监听器: got=%d want=%d", after, before)
		}
		if err := server.Start(context.Background()); err == nil {
			t.Errorf("停机后仍允许 Start")
		}
	})
}
