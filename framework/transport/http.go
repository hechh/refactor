// Package transport 提供受生命周期管理的 HTTPS 传输组件。
//
// 组件只接收已绑定的监听器、处理器与 TLS 选项，不读取业务配置或路由实现；
// 停机时先关闭监听器，再在调用方时限内排空在途请求，超时后取消并关闭剩余连接。
package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"platform-admin/framework/lifecycle"
	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

type httpState uint8

const (
	_HTTP_STATE_NEW httpState = iota
	_HTTP_STATE_STARTING
	_HTTP_STATE_RUNNING
	_HTTP_STATE_STOPPING
	_HTTP_STATE_STOPPED
)

// HTTPOptions 承载 HTTPS 传输的全部注入参数，不提供隐藏的容量或时限默认值。
type HTTPOptions struct {
	Listener          net.Listener  // 已绑定的监听器；构造成功后所有权交给传输组件
	Handler           http.Handler  // HTTPS 请求处理器，不能为空
	TLSConfig         *tls.Config   // 服务端证书与可选客户端证书校验配置，不能为空
	ReadHeaderTimeout time.Duration // 读取请求头超时，必须大于 0
	ReadTimeout       time.Duration // 读取整个请求超时，必须大于 0
	WriteTimeout      time.Duration // 写响应超时，必须大于 0
	IdleTimeout       time.Duration // 空闲连接超时，必须大于 0
	MaxHeaderBytes    int           // 请求头字节上限，必须大于 0
	Logger            *slog.Logger  // 后台协程异常日志出口，nil 时使用 slog.Default
}

// HTTPServer 是可由生命周期管理器托管的 HTTPS 组件。
type HTTPServer struct {
	listener   net.Listener       // 注入的监听器，由传输组件负责关闭
	server     *http.Server       // Go 标准库 HTTPS 服务
	logger     *slog.Logger       // 后台协程异常与 TLS 诊断日志出口
	baseCancel context.CancelFunc // 取消由 base context 派生的全部在途请求上下文
	serveDone  chan struct{}      // serve 协程退出后关闭
	serveErr   error              // serve 非正常退出时的错误，受 mu 保护
	mu         sync.Mutex         // 保护启停状态与停机结果
	state      httpState          // 当前启停状态
	stopDone   chan struct{}      // 首次停机完成后关闭，供并发 Stop 等待
	stopErr    error              // 首次停机结果，后续 Stop 原样返回
}

var _ lifecycle.IComponent = (*HTTPServer)(nil)

// NewHTTPServer 校验注入参数并构造尚未启动的 HTTPS 组件。
//
// 构造不监听、不启动协程；监听器在构造成功后归组件所有，失败时由调用方清理。
func NewHTTPServer(options HTTPOptions) (*HTTPServer, error) {
	if err := validateHTTPOptions(options); err != nil {
		return nil, err
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	server := &http.Server{
		Handler:           options.Handler,
		TLSConfig:         options.TLSConfig.Clone(),
		ReadHeaderTimeout: options.ReadHeaderTimeout,
		ReadTimeout:       options.ReadTimeout,
		WriteTimeout:      options.WriteTimeout,
		IdleTimeout:       options.IdleTimeout,
		MaxHeaderBytes:    options.MaxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
	return &HTTPServer{
		listener:  options.Listener,
		server:    server,
		logger:    logger,
		serveDone: make(chan struct{}),
		state:     _HTTP_STATE_NEW,
	}, nil
}

// validateHTTPOptions 拒绝缺失依赖和未注入的正数限制，避免静默退回无限等待。
func validateHTTPOptions(options HTTPOptions) error {
	if options.Listener == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "创建 HTTPS 传输失败: 监听器不能为空")
	}
	if options.Handler == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "创建 HTTPS 传输失败: 处理器不能为空")
	}
	if options.TLSConfig == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "创建 HTTPS 传输失败: TLS 配置不能为空")
	}
	for _, limit := range []struct {
		name  string
		value time.Duration
	}{
		{"ReadHeaderTimeout", options.ReadHeaderTimeout},
		{"ReadTimeout", options.ReadTimeout},
		{"WriteTimeout", options.WriteTimeout},
		{"IdleTimeout", options.IdleTimeout},
	} {
		if limit.value <= 0 {
			return uerror.New(packet.ErrorCode_UNKNOWN, "创建 HTTPS 传输失败: "+limit.name+" 必须大于 0")
		}
	}
	if options.MaxHeaderBytes <= 0 {
		return uerror.New(packet.ErrorCode_UNKNOWN, "创建 HTTPS 传输失败: MaxHeaderBytes 必须大于 0")
	}
	return nil
}

// readyListener 在 Serve 进入 Accept 时发出就绪信号，使 Start 不在 TLS 配置失败前返回。
type readyListener struct {
	net.Listener
	once  sync.Once
	ready chan struct{}
}

// Accept 首次被调用时关闭就绪信号，再委托底层监听器接受连接。
func (l *readyListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.ready) })
	return l.Listener.Accept()
}

// Start 启动 HTTPS 服务并在服务循环已进入 Accept 后返回就绪。
//
// 启动失败时取消派生的上下文、关闭注入的监听器并等待服务协程退出；失败组件不留给管理器回滚。
func (s *HTTPServer) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.state != _HTTP_STATE_NEW {
		s.mu.Unlock()
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动 HTTPS 传输失败: 组件状态不允许启动")
	}
	s.state = _HTTP_STATE_STARTING
	s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		startErr := uerror.Errorf(packet.ErrorCode_UNKNOWN, "启动 HTTPS 传输失败: %w", err)
		closeErr := normalizeTransportCloseError(s.listener.Close())
		s.mu.Lock()
		s.state = _HTTP_STATE_STOPPED
		s.mu.Unlock()
		// 同时保留上下文被取消的启动原因与监听器释放错误。
		return errors.Join(startErr, closeErr)
	}

	// BaseContext 独立于启动上下文：启动成功返回后其取消不会误取消后续请求，
	// 但停机超时时可通过保存的取消函数取消全部在途请求。
	baseCtx, baseCancel := context.WithCancel(context.Background())
	s.baseCancel = baseCancel
	s.server.BaseContext = func(net.Listener) context.Context { return baseCtx }
	ready := &readyListener{Listener: s.listener, ready: make(chan struct{})}
	go s.serve(ready)

	select {
	case <-ready.ready:
		select {
		case <-s.serveDone:
			return s.finishFailedStart(s.startFailure())
		default:
		}
		s.mu.Lock()
		s.state = _HTTP_STATE_RUNNING
		s.mu.Unlock()
		return nil
	case <-s.serveDone:
		return s.finishFailedStart(s.startFailure())
	case <-ctx.Done():
		startErr := uerror.Errorf(packet.ErrorCode_UNKNOWN, "启动 HTTPS 传输失败: %w", ctx.Err())
		// 启动中被取消时先取消派生上下文，再关闭服务与注入监听器，并等待服务协程退出。
		s.baseCancel()
		serverCloseErr := normalizeTransportCloseError(s.server.Close())
		listenerCloseErr := normalizeTransportCloseError(s.listener.Close())
		<-s.serveDone
		s.mu.Lock()
		s.state = _HTTP_STATE_STOPPED
		s.mu.Unlock()
		// 保留启动失败和两项清理失败，避免上下文原因或资源错误被覆盖。
		return errors.Join(startErr, serverCloseErr, listenerCloseErr)
	}
}

// startFailure 把服务协程的退出原因包装成启动失败；缺少原因时不报告就绪。
func (s *HTTPServer) startFailure() error {
	s.mu.Lock()
	serveErr := s.serveErr
	s.mu.Unlock()
	if serveErr == nil {
		return uerror.New(packet.ErrorCode_UNKNOWN, "启动 HTTPS 传输失败: 服务在就绪前退出")
	}
	return uerror.Errorf(packet.ErrorCode_UNKNOWN, "启动 HTTPS 传输失败: %w", serveErr)
}

// finishFailedStart 释放启动流程已取得的资源；它只负责清理当前失败组件自身。
func (s *HTTPServer) finishFailedStart(startErr error) error {
	s.baseCancel()
	// 服务协程已退出，关闭操作用于释放其监听器并把服务端标记为不可复用。
	serverCloseErr := normalizeTransportCloseError(s.server.Close())
	listenerCloseErr := normalizeTransportCloseError(s.listener.Close())
	s.mu.Lock()
	s.state = _HTTP_STATE_STOPPED
	s.mu.Unlock()
	// 保留启动失败与资源释放错误；已关闭的监听器由 normalizeTransportCloseError 忽略。
	return errors.Join(startErr, serverCloseErr, listenerCloseErr)
}

// serve 运行标准库 HTTPS 服务并报告非正常退出。
// 服务协程由 Start 启动，Shutdown/Close 或启动失败会通过关闭监听器令其退出。
func (s *HTTPServer) serve(listener net.Listener) {
	var serveErr error
	defer func() {
		if recovered := recover(); recovered != nil {
			s.logger.Error("HTTPS 传输后台协程异常", "stack", string(debug.Stack()))
			serveErr = uerror.New(packet.ErrorCode_UNKNOWN, "HTTPS 服务异常退出")
		}
		s.mu.Lock()
		s.serveErr = serveErr
		close(s.serveDone)
		s.mu.Unlock()
	}()
	if err := s.server.ServeTLS(listener, "", ""); err != nil &&
		!errors.Is(err, http.ErrServerClosed) {
		serveErr = uerror.Errorf(packet.ErrorCode_UNKNOWN, "HTTPS 服务异常退出: %w", err)
	}
}

// Stop 先关闭监听器并在 ctx 时限内排空在途请求；超时或取消时取消并关闭剩余连接。
//
// 首次调用后结果固定，重复或并发 Stop 返回同一结果且不再次释放资源。
// 启动失败或未启动的组件收到 Stop 时不会启动服务；未启动的监听器会被关闭。
func (s *HTTPServer) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	switch s.state {
	case _HTTP_STATE_STOPPED:
		err := s.stopErr
		s.mu.Unlock()
		return err
	case _HTTP_STATE_STOPPING:
		done := s.stopDone
		s.mu.Unlock()
		<-done
		s.mu.Lock()
		err := s.stopErr
		s.mu.Unlock()
		return err
	case _HTTP_STATE_STARTING:
		s.mu.Unlock()
		return uerror.New(packet.ErrorCode_UNKNOWN, "停止 HTTPS 传输失败: 组件正在启动")
	case _HTTP_STATE_NEW:
		s.state = _HTTP_STATE_STOPPING
		done := make(chan struct{})
		s.stopDone = done
		s.mu.Unlock()
		err := normalizeTransportCloseError(s.listener.Close())
		s.mu.Lock()
		s.stopErr = err
		s.state = _HTTP_STATE_STOPPED
		close(done)
		s.mu.Unlock()
		return err
	case _HTTP_STATE_RUNNING:
		s.state = _HTTP_STATE_STOPPING
		done := make(chan struct{})
		s.stopDone = done
		s.mu.Unlock()

		err := s.shutdown(ctx)
		s.mu.Lock()
		s.stopErr = err
		s.state = _HTTP_STATE_STOPPED
		close(done)
		s.mu.Unlock()
		return err
	default:
		s.mu.Unlock()
		return uerror.New(packet.ErrorCode_UNKNOWN, "停止 HTTPS 传输失败: 组件状态不合法")
	}
}

// shutdown 在正常排空与强制关闭之间切换；超时后先取消在途上下文再关闭连接，
// 不等待仍不响应取消的处理器，并把排空错误与其他清理错误合并返回。
func (s *HTTPServer) shutdown(ctx context.Context) error {
	drainErr := s.server.Shutdown(ctx)
	if drainErr == nil {
		s.baseCancel()
		<-s.serveDone
		s.mu.Lock()
		serveErr := s.serveErr
		s.mu.Unlock()
		return serveErr
	}

	failure := uerror.Errorf(packet.ErrorCode_UNKNOWN, "HTTPS 排空未完成: %w", drainErr)
	// Shutdown 已关闭监听器但排空未完成：先取消全部在途请求上下文，再强制关闭剩余连接。
	s.baseCancel()
	closeErr := normalizeTransportCloseError(s.server.Close())
	<-s.serveDone
	s.mu.Lock()
	serveErr := s.serveErr
	s.mu.Unlock()
	// 合并排空、关闭与服务协程错误，确保没有把未排空的调用报告为已完成。
	return errors.Join(failure, closeErr, serveErr)
}

// normalizeTransportCloseError 把关闭已完成或重复关闭视为成功，其他错误保留原因链。
func normalizeTransportCloseError(err error) error {
	if err == nil || errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return uerror.Errorf(packet.ErrorCode_UNKNOWN, "关闭 HTTPS 传输失败: %w", err)
}
