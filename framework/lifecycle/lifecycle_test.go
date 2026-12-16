package lifecycle

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const _TEST_WAIT_TIMEOUT = 5 * time.Second

type testComponent struct {
	start func(context.Context) error
	stop  func(context.Context) error
}

// Start 调用测试用例注入的启动函数。
func (c testComponent) Start(ctx context.Context) error {
	if c.start == nil {
		return nil
	}
	return c.start(ctx)
}

// Stop 调用测试用例注入的停机函数。
func (c testComponent) Stop(ctx context.Context) error {
	if c.stop == nil {
		return nil
	}
	return c.stop(ctx)
}

type callRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *callRecorder) add(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *callRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func waitForSignal(t *testing.T, signal <-chan struct{}, description string) bool {
	t.Helper()
	select {
	case <-signal:
		return true
	case <-time.After(_TEST_WAIT_TIMEOUT):
		t.Errorf("等待%s超时", description)
		return false
	}
}

func waitForError(t *testing.T, result <-chan error, description string) (error, bool) {
	t.Helper()
	select {
	case err := <-result:
		return err, true
	case <-time.After(_TEST_WAIT_TIMEOUT):
		t.Errorf("等待%s超时", description)
		return nil, false
	}
}

// Test_Start_RollsBackStartedPrefix 覆盖 BR-23/AC-60 的启动失败逆序回滚。
func Test_Start_RollsBackStartedPrefix(t *testing.T) {
	t.Run("[BR-23/AC-60] 第三组件启动失败时逆序回滚前缀且不停止失败组件", func(t *testing.T) {
		var calls callRecorder
		var invalidStopContext atomic.Bool
		startFailure := errors.New("组件 C 启动失败")
		stopFailure := errors.New("组件 B 清理失败")
		build := func(label string, onStart, onStop func() error) IComponent {
			return testComponent{
				start: func(ctx context.Context) error {
					calls.add("start " + label)
					if onStart != nil {
						return onStart()
					}
					return nil
				},
				stop: func(ctx context.Context) error {
					calls.add("stop " + label)
					if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
						invalidStopContext.Store(true)
					}
					if onStop != nil {
						return onStop()
					}
					return nil
				},
			}
		}

		manager := NewManager(time.Second)
		components := []IComponent{
			build("A", nil, nil),
			build("B", nil, func() error { return stopFailure }),
			build("C", func() error { return startFailure }, nil),
			build("D", nil, nil),
		}
		for _, component := range components {
			if err := manager.Register(component); err != nil {
				t.Fatalf("注册组件失败: %v", err)
			}
		}

		err := manager.Start(context.Background())
		if err == nil {
			t.Errorf("启动返回 nil，期望失败")
		} else {
			if !errors.Is(err, startFailure) {
				t.Errorf("启动错误未保留原始失败: got=%v want errors.Is startFailure", err)
			}
			if !errors.Is(err, stopFailure) {
				t.Errorf("启动错误未合并回滚失败: got=%v want errors.Is stopFailure", err)
			}
		}

		wantCalls := []string{"start A", "start B", "start C", "stop B", "stop A"}
		if got := calls.snapshot(); !reflect.DeepEqual(got, wantCalls) {
			t.Errorf("调用顺序 got=%v want=%v", got, wantCalls)
		}
		if invalidStopContext.Load() {
			t.Errorf("回滚的 Stop 上下文必须带未到期的期限")
		}

		before := calls.snapshot()
		if err := manager.Start(context.Background()); err == nil {
			t.Errorf("启动失败后再次 Start 仍被接受")
		}
		if err := manager.Register(testComponent{}); err == nil {
			t.Errorf("启动失败后仍允许注册组件")
		}
		if err := manager.Stop(context.Background()); err != nil {
			t.Errorf("启动失败并完成回滚后 Stop 返回错误: got=%v want=nil", err)
		}
		if got := calls.snapshot(); !reflect.DeepEqual(got, before) {
			t.Errorf("失败后 Stop 重复清理 got=%v want=%v", got, before)
		}
	})
}

// Test_Start_RejectsInvalidTransitions 覆盖 BR-23 的非法启停状态与预算边界。
func Test_Start_RejectsInvalidTransitions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
	}{
		{"[BR-23/AC-60] 停机预算为零时拒绝启动", 0},
		{"[BR-23/AC-60] 停机预算为负时拒绝启动", -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var startCalls atomic.Int32
			var stopCalls atomic.Int32
			manager := NewManager(tc.timeout)
			component := testComponent{
				start: func(context.Context) error {
					startCalls.Add(1)
					return nil
				},
				stop: func(context.Context) error {
					stopCalls.Add(1)
					return nil
				},
			}
			if err := manager.Register(component); err != nil {
				t.Fatalf("注册组件失败: %v", err)
			}
			if err := manager.Start(context.Background()); err == nil {
				t.Errorf("非正停机预算仍启动成功")
			}
			if got := startCalls.Load(); got != 0 {
				t.Errorf("非法停机预算下 Start 调用次数 got=%d want=0", got)
			}
			if got := stopCalls.Load(); got != 0 {
				t.Errorf("非法停机预算下 Stop 调用次数 got=%d want=0", got)
			}
		})
	}

	t.Run("[BR-23/AC-60] 启动前上下文已取消不启动或清理任何组件", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var startCalls atomic.Int32
		var stopCalls atomic.Int32
		manager := NewManager(time.Second)
		component := testComponent{
			start: func(context.Context) error {
				startCalls.Add(1)
				return nil
			},
			stop: func(context.Context) error {
				stopCalls.Add(1)
				return nil
			},
		}
		if err := manager.Register(component); err != nil {
			t.Fatalf("注册组件失败: %v", err)
		}
		err := manager.Start(ctx)
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Errorf("已取消上下文启动结果 got=%v want errors.Is context.Canceled", err)
		}
		if got := startCalls.Load(); got != 0 {
			t.Errorf("已取消上下文 Start 调用次数 got=%d want=0", got)
		}
		if got := stopCalls.Load(); got != 0 {
			t.Errorf("没有已启动组件时 Stop 调用次数 got=%d want=0", got)
		}
	})

	t.Run("[BR-23/AC-61] 注册在启动后关闭且拒绝空组件", func(t *testing.T) {
		manager := NewManager(time.Second)
		if err := manager.Register(nil); err == nil {
			t.Errorf("Register(nil) 返回 nil，期望错误")
		}
		var startCalls atomic.Int32
		component := testComponent{start: func(context.Context) error {
			startCalls.Add(1)
			return nil
		}}
		if err := manager.Register(component); err != nil {
			t.Fatalf("注册组件失败: %v", err)
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatalf("启动失败: %v", err)
		}
		if err := manager.Register(testComponent{}); err == nil {
			t.Errorf("启动后仍允许注册组件")
		}
		if err := manager.Start(context.Background()); err == nil {
			t.Errorf("第二次 Start 仍被接受")
		}
		if got := startCalls.Load(); got != 1 {
			t.Errorf("重复 Start 后启动调用次数 got=%d want=1", got)
		}
		if err := manager.Stop(context.Background()); err != nil {
			t.Errorf("停止已启动组件失败: got=%v want=nil", err)
		}
	})
}

// Test_Stop_ReverseOrderAndMergesErrors 覆盖 BR-23/AC-61 的逆序停机与重复调用。
func Test_Stop_ReverseOrderAndMergesErrors(t *testing.T) {
	t.Run("[BR-23/AC-61] 逆序停止并合并错误，重复调用不再执行组件", func(t *testing.T) {
		var calls callRecorder
		stopFailure := errors.New("组件 B 释放失败")
		manager := NewManager(time.Second)
		for _, label := range []string{"A", "B", "C"} {
			name := label
			component := testComponent{
				start: func(context.Context) error {
					calls.add("start " + name)
					return nil
				},
				stop: func(context.Context) error {
					calls.add("stop " + name)
					if name == "B" {
						return stopFailure
					}
					return nil
				},
			}
			if err := manager.Register(component); err != nil {
				t.Fatalf("注册组件 %s 失败: %v", name, err)
			}
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatalf("启动失败: %v", err)
		}

		err := manager.Stop(context.Background())
		if err == nil || !errors.Is(err, stopFailure) {
			t.Errorf("停止结果 got=%v want errors.Is stopFailure", err)
		}
		wantCalls := []string{"start A", "start B", "start C", "stop C", "stop B", "stop A"}
		if got := calls.snapshot(); !reflect.DeepEqual(got, wantCalls) {
			t.Errorf("调用顺序 got=%v want=%v", got, wantCalls)
		}
		before := calls.snapshot()
		secondErr := manager.Stop(context.Background())
		if !errors.Is(secondErr, stopFailure) {
			t.Errorf("重复 Stop 结果 got=%v want errors.Is stopFailure", secondErr)
		}
		if got := calls.snapshot(); !reflect.DeepEqual(got, before) {
			t.Errorf("重复 Stop 再次执行清理 got=%v want=%v", got, before)
		}
		if err := manager.Start(context.Background()); err == nil {
			t.Errorf("停止后再次 Start 仍被接受")
		}
	})
}

// Test_Stop_BeforeStartDoesNotRunComponents 覆盖 BR-23/AC-61 的未启动停机边界。
func Test_Stop_BeforeStartDoesNotRunComponents(t *testing.T) {
	t.Run("[BR-23/AC-61] 未启动即停机为空操作且阻止后续启动", func(t *testing.T) {
		var startCalls atomic.Int32
		var stopCalls atomic.Int32
		manager := NewManager(time.Second)
		component := testComponent{
			start: func(context.Context) error {
				startCalls.Add(1)
				return nil
			},
			stop: func(context.Context) error {
				stopCalls.Add(1)
				return nil
			},
		}
		if err := manager.Register(component); err != nil {
			t.Fatalf("注册组件失败: %v", err)
		}
		if err := manager.Stop(context.Background()); err != nil {
			t.Errorf("未启动停机结果 got=%v want=nil", err)
		}
		if startCalls.Load() != 0 || stopCalls.Load() != 0 {
			t.Errorf(
				"未启动停机调用了组件: start=%d stop=%d, want start=0 stop=0",
				startCalls.Load(),
				stopCalls.Load(),
			)
		}
		if err := manager.Start(context.Background()); err == nil {
			t.Errorf("停机后仍允许 Start")
		}
	})
}

// Test_Stop_ConcurrentCallsStopOnce 覆盖 BR-23/AC-61 的并发重复停机。
func Test_Stop_ConcurrentCallsStopOnce(t *testing.T) {
	t.Run("[BR-23/AC-61] 并发停机只执行一次并共享清理结果", func(t *testing.T) {
		stopFailure := errors.New("共享的停机失败")
		stopEntered := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
		var stopCalls atomic.Int32
		manager := NewManager(time.Second)
		component := testComponent{
			start: func(context.Context) error { return nil },
			stop: func(context.Context) error {
				stopCalls.Add(1)
				close(stopEntered)
				<-release
				return stopFailure
			},
		}
		if err := manager.Register(component); err != nil {
			t.Fatalf("注册组件失败: %v", err)
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatalf("启动失败: %v", err)
		}

		const waiters = 4
		firstResult := make(chan error, 1)
		go func() { firstResult <- manager.Stop(context.Background()) }()
		if !waitForSignal(t, stopEntered, "首个停机进入组件") {
			return
		}

		ready := make(chan struct{}, waiters)
		gate := make(chan struct{})
		results := make(chan error, waiters)
		for i := 0; i < waiters; i++ {
			go func() {
				ready <- struct{}{}
				<-gate
				results <- manager.Stop(context.Background())
			}()
		}
		for i := 0; i < waiters; i++ {
			<-ready
		}
		close(gate)
		releaseOnce.Do(func() { close(release) })

		firstErr, ok := waitForError(t, firstResult, "首个停机返回")
		if !ok {
			return
		}
		if !errors.Is(firstErr, stopFailure) {
			t.Errorf("首个停机结果 got=%v want errors.Is stopFailure", firstErr)
		}
		for i := 0; i < waiters; i++ {
			err, received := waitForError(t, results, "并发停机返回")
			if !received {
				return
			}
			if !errors.Is(err, stopFailure) {
				t.Errorf("并发停机结果 got=%v want errors.Is stopFailure", err)
			}
		}
		if got := stopCalls.Load(); got != 1 {
			t.Errorf("并发停机组件调用次数 got=%d want=1", got)
		}
	})
}

// Test_Stop_BoundsBlockingComponentAndContinues 覆盖 BR-23/AC-64 的组件停机超时。
func Test_Stop_BoundsBlockingComponentAndContinues(t *testing.T) {
	t.Run("[BR-23/AC-64] 组件停止不理会期限时超时返回并继续逆序清理", func(t *testing.T) {
		const stopBudget = 80 * time.Millisecond
		manager := NewManager(stopBudget)
		release := make(chan struct{})
		var releaseOnce sync.Once
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

		stopEntered := make(chan struct{})
		blockedDone := make(chan struct{})
		var calls callRecorder
		components := []IComponent{
			testComponent{
				start: func(context.Context) error { return nil },
				stop: func(context.Context) error {
					calls.add("stop A")
					return nil
				},
			},
			testComponent{
				start: func(context.Context) error { return nil },
				stop: func(context.Context) error {
					calls.add("stop B")
					return nil
				},
			},
			testComponent{
				start: func(context.Context) error { return nil },
				stop: func(context.Context) error {
					close(stopEntered)
					<-release
					close(blockedDone)
					return nil
				},
			},
		}
		for _, component := range components {
			if err := manager.Register(component); err != nil {
				t.Fatalf("注册组件失败: %v", err)
			}
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatalf("启动失败: %v", err)
		}

		result := make(chan error, 1)
		go func() { result <- manager.Stop(context.Background()) }()
		if !waitForSignal(t, stopEntered, "阻塞组件进入停机") {
			return
		}
		err, ok := waitForError(t, result, "超时停机返回")
		if !ok {
			return
		}
		if err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("超时停机结果 got=%v want errors.Is context.DeadlineExceeded", err)
		}
		wantCalls := []string{"stop B", "stop A"}
		if got := calls.snapshot(); !reflect.DeepEqual(got, wantCalls) {
			t.Errorf("超时后继续清理顺序 got=%v want=%v", got, wantCalls)
		}

		releaseOnce.Do(func() { close(release) })
		if !waitForSignal(t, blockedDone, "被超时放弃的组件停止返回") {
			return
		}
	})
}

// Test_Stop_HonorsContextDeadlineAndContinuesCleanup 覆盖 BR-23/AC-64 的调用方停机预算。
func Test_Stop_HonorsContextDeadlineAndContinuesCleanup(t *testing.T) {
	t.Run("[BR-23/AC-64] 调用方停机预算到期后仍为后续组件提供新的有界期限", func(t *testing.T) {
		const callerBudget = 100 * time.Millisecond
		callerCtx, cancel := context.WithTimeout(context.Background(), callerBudget)
		defer cancel()
		callerDeadline, hasDeadline := callerCtx.Deadline()
		if !hasDeadline {
			t.Fatalf("测试上下文没有截止时间")
		}

		stopBEntered := make(chan struct{})
		var bBudgetMatchesCaller atomic.Bool
		var aGotFreshBudget atomic.Bool
		manager := NewManager(2 * time.Second)
		components := []IComponent{
			testComponent{
				start: func(context.Context) error { return nil },
				stop: func(ctx context.Context) error {
					deadline, has := ctx.Deadline()
					aGotFreshBudget.Store(has && ctx.Err() == nil && deadline.After(callerDeadline))
					return nil
				},
			},
			testComponent{
				start: func(context.Context) error { return nil },
				stop: func(ctx context.Context) error {
					deadline, has := ctx.Deadline()
					bBudgetMatchesCaller.Store(has && !deadline.After(callerDeadline))
					close(stopBEntered)
					<-ctx.Done()
					return ctx.Err()
				},
			},
		}
		for _, component := range components {
			if err := manager.Register(component); err != nil {
				t.Fatalf("注册组件失败: %v", err)
			}
		}
		if err := manager.Start(context.Background()); err != nil {
			t.Fatalf("启动失败: %v", err)
		}

		result := make(chan error, 1)
		go func() { result <- manager.Stop(callerCtx) }()
		if !waitForSignal(t, stopBEntered, "第二个组件进入停机") {
			return
		}
		err, ok := waitForError(t, result, "调用方预算到期后的停机返回")
		if !ok {
			return
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("停机结果 got=%v want errors.Is context.DeadlineExceeded", err)
		}
		if !bBudgetMatchesCaller.Load() {
			t.Errorf("组件 Stop 未受调用方停机截止时间约束")
		}
		if !aGotFreshBudget.Load() {
			t.Errorf("调用方预算到期后清理组件未获得新的有界上下文")
		}
	})
}

// Test_Run_CancelStopsInReverse 覆盖 BR-23/AC-61 的取消触发逆序停机。
func Test_Run_CancelStopsInReverse(t *testing.T) {
	t.Run("[BR-23/AC-61] 上下文取消触发逆序停机并返回清理错误", func(t *testing.T) {
		var calls callRecorder
		stopFailure := errors.New("组件 B 清理失败")
		started := make(chan struct{})
		manager := NewManager(time.Second)
		components := []IComponent{
			testComponent{
				start: func(context.Context) error {
					calls.add("start A")
					return nil
				},
				stop: func(context.Context) error {
					calls.add("stop A")
					return nil
				},
			},
			testComponent{
				start: func(context.Context) error {
					calls.add("start B")
					close(started)
					return nil
				},
				stop: func(context.Context) error {
					calls.add("stop B")
					return stopFailure
				},
			},
		}
		for _, component := range components {
			if err := manager.Register(component); err != nil {
				t.Fatalf("注册组件失败: %v", err)
			}
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- manager.Run(ctx) }()
		if !waitForSignal(t, started, "组件启动完成") {
			return
		}
		cancel()
		err, ok := waitForError(t, result, "取消后的 Run 返回")
		if !ok {
			return
		}
		if !errors.Is(err, stopFailure) {
			t.Errorf("Run 结果 got=%v want errors.Is stopFailure", err)
		}
		if errors.Is(err, context.Canceled) {
			t.Errorf("正常上下文取消被报告为停机失败: got=%v", err)
		}
		wantCalls := []string{"start A", "start B", "stop B", "stop A"}
		if got := calls.snapshot(); !reflect.DeepEqual(got, wantCalls) {
			t.Errorf("Run 调用顺序 got=%v want=%v", got, wantCalls)
		}
	})
}

// Test_Run_StartFailureReturnsWithoutWaitingForCancel 覆盖 BR-23/AC-60 的启动失败退出。
func Test_Run_StartFailureReturnsWithoutWaitingForCancel(t *testing.T) {
	t.Run("[BR-23/AC-60] 启动失败立即回滚并返回，不等待未取消的上下文", func(t *testing.T) {
		startFailure := errors.New("组件启动失败")
		var stopCalls atomic.Int32
		manager := NewManager(time.Second)
		component := testComponent{
			start: func(context.Context) error { return startFailure },
			stop: func(context.Context) error {
				stopCalls.Add(1)
				return nil
			},
		}
		if err := manager.Register(component); err != nil {
			t.Fatalf("注册组件失败: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- manager.Run(ctx) }()
		err, ok := waitForError(t, result, "启动失败的 Run 返回")
		if !ok {
			return
		}
		if !errors.Is(err, startFailure) {
			t.Errorf("Run 结果 got=%v want errors.Is startFailure", err)
		}
		if got := stopCalls.Load(); got != 0 {
			t.Errorf("启动失败的组件不应被管理器停止: got=%d want=0", got)
		}
	})
}
