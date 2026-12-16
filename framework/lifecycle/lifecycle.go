// Package lifecycle 定义受管进程组件的启停契约与顺序调度。
//
// 管理器只按显式注册顺序调用组件，不持有组件内部状态，不建立全局注册表，也不处理进程信号。
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// IComponent 是受管理器托管的组件契约。
//
// Start 按注册顺序调用；返回错误时，组件必须自行清理本次已取得的资源。
// Stop 按注册逆序调用；实现必须在 ctx 期限内释放资源，并保证重复释放无副作用。
type IComponent interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}

type managerState uint8

const (
	_STATE_NEW managerState = iota
	_STATE_STARTING
	_STATE_RUNNING
	_STATE_STOPPING
	_STATE_STOPPED
)

var errInvalidState = errors.New("生命周期管理器状态不允许此操作")

// Manager 按注册顺序启动组件，并在失败或停机时逆序清理。
//
// 零值 Manager 没有有效停机预算，Start 会在调用任何组件前拒绝。
type Manager struct {
	mu          sync.Mutex    // 保护注册表与启停状态，调用组件期间不持有
	stopTimeout time.Duration // 每个组件停机或回滚调用的独立最大时限
	state       managerState  // 管理器当前状态
	entries     []IComponent  // 按注册顺序固定的组件
	started     []IComponent  // 已成功启动且待回滚或停止的前缀
	stopDone    chan struct{} // 首次停机完成后关闭，供并发 Stop 等待
	stopErr     error         // 首次正常停机的结果，后续 Stop 原样返回
}

// NewManager 创建按注册顺序启停的管理器。
//
// stopTimeout 是每个组件 Stop 或回滚调用的独立预算，必须大于 0；这里不提供生产默认值。
func NewManager(stopTimeout time.Duration) *Manager {
	return &Manager{stopTimeout: stopTimeout, state: _STATE_NEW}
}

// Register 在启动前追加组件；启动或停机开始后关闭注册。
func (m *Manager) Register(component IComponent) error {
	if component == nil {
		return errors.New("注册生命周期组件失败: 组件为空")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != _STATE_NEW {
		return fmt.Errorf("注册生命周期组件失败: %w", errInvalidState)
	}
	m.entries = append(m.entries, component)
	return nil
}

// Start 按注册顺序启动组件，全部成功后才进入运行态。
//
// 组件启动失败时由该组件自行清理本次资源；管理器只逆序回滚此前已成功启动的前缀，
// 并返回与回滚错误合并后的结果。同一管理器只允许启动一次。
func (m *Manager) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.state != _STATE_NEW {
		m.mu.Unlock()
		return fmt.Errorf("启动生命周期管理器失败: %w", errInvalidState)
	}
	if m.stopTimeout <= 0 {
		m.mu.Unlock()
		return errors.New("启动生命周期管理器失败: 停机预算必须大于 0")
	}
	m.state = _STATE_STARTING
	entries := append([]IComponent(nil), m.entries...)
	m.mu.Unlock()

	started, startErr := startSequential(ctx, entries)
	if startErr == nil {
		m.mu.Lock()
		m.started = started
		m.state = _STATE_RUNNING
		m.mu.Unlock()
		return nil
	}

	// 回滚不沿用可能已取消的启动上下文，每个已启动组件都会获得独立的有界清理期限。
	rollbackErr := m.stopStarted(context.Background(), started)
	m.mu.Lock()
	m.started = nil
	m.state = _STATE_STOPPED
	m.mu.Unlock()
	// 同时保留启动失败原因与回滚失败原因，便于根因和清理责任分别排查。
	return errors.Join(startErr, rollbackErr)
}

// startSequential 只返回已成功启动的前缀；失败组件和其后的组件不在返回值中。
func startSequential(ctx context.Context, entries []IComponent) ([]IComponent, error) {
	started := make([]IComponent, 0, len(entries))
	for index, component := range entries {
		if err := ctx.Err(); err != nil {
			return started, fmt.Errorf("启动第 %d 个生命周期组件前上下文已结束: %w", index+1, err)
		}
		if err := component.Start(ctx); err != nil {
			return started, fmt.Errorf("启动第 %d 个生命周期组件失败: %w", index+1, err)
		}
		started = append(started, component)
	}
	return started, nil
}

// Stop 逆序停止已成功启动的组件并返回合并后的清理错误。
//
// 首次调用后结果固定，并发或后续调用只等待或返回首次结果，不再次调用组件。
// 调用方 ctx 的截止时间会收紧当前组件的停机预算；父上下文取消或预算耗尽不会跳过
// 后续组件，它们仍各自获得构造时注入的独立有界上下文继续清理。
func (m *Manager) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	switch m.state {
	case _STATE_STOPPED:
		err := m.stopErr
		m.mu.Unlock()
		return err
	case _STATE_STOPPING:
		done := m.stopDone
		m.mu.Unlock()
		<-done
		m.mu.Lock()
		err := m.stopErr
		m.mu.Unlock()
		return err
	case _STATE_NEW:
		m.state = _STATE_STOPPED
		m.mu.Unlock()
		return nil
	case _STATE_STARTING:
		m.mu.Unlock()
		return fmt.Errorf("停止生命周期管理器失败: %w", errInvalidState)
	case _STATE_RUNNING:
		m.state = _STATE_STOPPING
		done := make(chan struct{})
		m.stopDone = done
		started := append([]IComponent(nil), m.started...)
		m.mu.Unlock()

		err := m.stopStarted(ctx, started)
		m.mu.Lock()
		m.stopErr = err
		m.state = _STATE_STOPPED
		close(done)
		m.mu.Unlock()
		return err
	default:
		m.mu.Unlock()
		return fmt.Errorf("停止生命周期管理器失败: %w", errInvalidState)
	}
}

// stopStarted 逆序停止给定前缀。每个 Stop 在独立协程中执行并有独立期限，
// 单个组件不返回也不会阻塞后续组件；超时后记录错误并继续清理，不会把仍在运行的
// Stop 报告为已完成；返回错误同样并入最终错误。
func (m *Manager) stopStarted(ctx context.Context, entries []IComponent) error {
	var failures []error
	parent := context.WithoutCancel(ctx)
	for index := len(entries) - 1; index >= 0; index-- {
		stepCtx, cancel := m.newStopContext(parent, ctx)
		component := entries[index]
		done := make(chan error, 1)
		go func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					slog.Error(
						"生命周期组件停止协程异常",
						"panic",
						fmt.Sprint(recovered),
						"stack",
						string(debug.Stack()),
					)
					done <- fmt.Errorf("停止生命周期组件时发生 panic")
				}
			}()
			done <- component.Stop(stepCtx)
		}()
		select {
		case err := <-done:
			cancel()
			if err != nil {
				failures = append(
					failures,
					fmt.Errorf("停止第 %d 个生命周期组件失败: %w", index+1, err),
				)
			}
		case <-stepCtx.Done():
			cancel()
			failures = append(
				failures,
				fmt.Errorf("停止第 %d 个生命周期组件超时: %w", index+1, stepCtx.Err()),
			)
		}
	}
	return errors.Join(failures...)
}

// newStopContext 在当前调用方预算早于注入时限时沿用调用方截止时间，
// 否则为组件创建独立的注入时限上下文；调用方取消本身不传播到清理协程。
func (m *Manager) newStopContext(parent, budgetContext context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := budgetContext.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining > 0 && remaining < m.stopTimeout {
			return context.WithDeadline(parent, deadline)
		}
	}
	return context.WithTimeout(parent, m.stopTimeout)
}

// Run 启动全部组件并等待 ctx 取消，随后逆序停机。
//
// ctx 取消是正常停机信号，不单独作为错误返回；返回值只包含启动或停机错误。
// 进程信号由入口转换为 ctx，本包不注册信号处理器。
func (m *Manager) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := m.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	return m.Stop(ctx)
}
