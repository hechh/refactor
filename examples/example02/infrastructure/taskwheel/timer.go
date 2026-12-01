package taskwheel

import (
	"errors"
	"log"
	"sync"
	"time"

	"example.com/ddd/timer/application"
	"github.com/ankur-anand/taskwheel"
)

type Timer struct {
	mu       sync.Mutex
	wheel    *taskwheel.HierarchicalTimingWheel[application.Invocation]
	exitCh   chan struct{}
	doneCh   chan struct{}
	closed   bool
	sequence uint64
}

var _ application.ITimer = (*Timer)(nil)

func NewTimer() *Timer { return &Timer{} }

func (d *Timer) Init() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.wheel != nil {
		return errors.New("taskwheel already initialized")
	}
	// Keep this backend's existing fixed geometry.
	intervals := []time.Duration{time.Millisecond, 10 * time.Millisecond, 100 * time.Millisecond, time.Second}
	slots := []int{100, 100, 100, 60}
	d.wheel = taskwheel.NewHierarchicalTimingWheel[application.Invocation](intervals, slots)
	d.exitCh = make(chan struct{})
	d.doneCh = make(chan struct{})
	go d.run()
	return nil
}

func (d *Timer) run() {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	defer close(d.doneCh)
	for {
		select {
		case <-d.exitCh:
			return
		case <-ticker.C:
			for _, item := range d.wheel.Tick() {
				select {
				case <-d.exitCh:
					return
				default:
				}
				if err := d.deliver(item.Value); err != nil && !errors.Is(err, application.ErrNotInitialized) {
					log.Printf("[taskwheel] callback failed: %v", err)
				}
			}
		}
	}
}

func (d *Timer) deliver(invocation application.Invocation) error {
	// The library rounds timeout placement to slots, which can be early.
	if invocation.ExpiresAt > time.Now().UnixMilli() {
		return d.Schedule(invocation)
	}
	return invocation.Run()
}

// Close drains in-flight callbacks; it must be called outside a callback.
func (d *Timer) Close() {
	d.mu.Lock()
	if d.wheel == nil {
		d.mu.Unlock()
		return
	}
	if !d.closed {
		d.closed = true
		close(d.exitCh)
	}
	done := d.doneCh
	d.mu.Unlock()
	<-done
}

func (d *Timer) Schedule(invocation application.Invocation) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.wheel == nil || d.closed {
		return application.ErrNotInitialized
	}
	if invocation.Interval <= 0 {
		return errors.New("interval must be at least 1ms")
	}
	delay := time.Until(time.UnixMilli(invocation.ExpiresAt))
	if delay <= 0 {
		delay = time.Millisecond
	}
	// Every occurrence gets a new backend ID, including repetitions.
	d.sequence++
	_, err := d.wheel.AfterTimeout(taskwheel.TimerID(d.sequence), invocation, delay)
	return err
}
