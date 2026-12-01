package lockfree_timer

import (
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"example.com/ddd/timer/application"
)

type Config struct {
	Size               int   `yaml:"size"`
	MinPeriodBitNumber int64 `yaml:"min_period_bit_number"`
}

type Timer struct {
	config    Config
	mu        sync.Mutex
	wheels    []*Wheel
	period    int64
	offset    int64
	startTime int64
	exitCh    chan struct{}
	taskCh    chan application.Invocation
	closed    bool
	wg        sync.WaitGroup
}

var _ application.ITimer = (*Timer)(nil)

func NewTimer(cfg Config) *Timer { return &Timer{config: cfg} }

func (d *Timer) Schedule(invocation application.Invocation) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.exitCh == nil || d.closed {
		return application.ErrNotInitialized
	}
	return d.schedule(invocation)
}

// The caller holds mu so placement cannot race a bucket being drained.
func (d *Timer) schedule(invocation application.Invocation) error {
	if invocation.Interval < d.period {
		return fmt.Errorf("interval must be at least %dms", d.period)
	}
	expire := invocation.ExpiresAt
	if expire <= d.startTime {
		expire = d.startTime + d.period
	}
	// Round up to a tick boundary, never executing before the deadline.
	expire = (expire + d.period - 1) & ^(d.period - 1)
	for _, wheel := range d.wheels {
		if bucket := wheel.Get(expire); bucket != nil {
			bucket.Push(invocation)
			return nil
		}
	}
	return errors.New("deadline exceeds timing-wheel capacity")
}

func (d *Timer) Init() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.exitCh != nil {
		return errors.New("lockfree timer already initialized")
	}
	// Bound shifts and the conversion from milliseconds to time.Duration.
	cfg := d.config
	if cfg.Size < 1 || cfg.Size > 6 || cfg.MinPeriodBitNumber < 0 || cfg.MinPeriodBitNumber > 32 {
		return errors.New("invalid timing-wheel configuration")
	}
	d.period = 1 << cfg.MinPeriodBitNumber
	d.offset = cfg.MinPeriodBitNumber
	if d.offset+10+int64(cfg.Size-1)*9 > 63 {
		return errors.New("timing-wheel capacity overflows int64")
	}
	d.wheels = make([]*Wheel, cfg.Size)
	offset := d.offset
	for i := range d.wheels {
		size := int64(512)
		if i == 0 {
			size = 1024
		}
		d.wheels[i] = NewWheel(size, offset)
		if i == 0 {
			offset += 10
		} else {
			offset += 9
		}
	}
	d.startTime = time.Now().UnixMilli() & ^(d.period - 1)
	for _, wheel := range d.wheels {
		wheel.Refresh(d.startTime)
	}
	d.exitCh = make(chan struct{})
	d.taskCh = make(chan application.Invocation, 100)
	for range cfg.Size {
		d.wg.Add(1)
		go d.consume()
	}
	d.wg.Add(1)
	go d.run()
	return nil
}

// Close drains in-flight callbacks; it must be called outside a callback.
func (d *Timer) Close() {
	d.mu.Lock()
	if d.exitCh == nil {
		d.mu.Unlock()
		return
	}
	if !d.closed {
		d.closed = true
		close(d.exitCh)
	}
	d.mu.Unlock()
	d.wg.Wait()
}

func (d *Timer) run() {
	ticker := time.NewTicker(time.Duration(d.period) * time.Millisecond)
	defer ticker.Stop()
	defer d.wg.Done()
	for {
		select {
		case <-d.exitCh:
			return
		case <-ticker.C:
			for _, invocation := range d.advance(time.Now().UnixMilli()) {
				select {
				case <-d.exitCh:
					return
				case d.taskCh <- invocation:
				}
			}
		}
	}
}

func (d *Timer) advance(now int64) []application.Invocation {
	d.mu.Lock()
	defer d.mu.Unlock()
	var due []application.Invocation
	for d.startTime+d.period <= now {
		d.startTime += d.period
		for _, wheel := range d.wheels {
			bucket := wheel.Get(d.startTime)
			if bucket == nil {
				continue
			}
			wheel.Refresh(d.startTime)
			for {
				invocation, ok := bucket.Pop()
				if !ok {
					break
				}
				if invocation.ExpiresAt <= d.startTime {
					due = append(due, invocation)
				} else if err := d.schedule(invocation); err != nil {
					log.Printf("[lockfree_timer] cascade failed: %v", err)
				}
			}
		}
	}
	return due
}

func (d *Timer) consume() {
	defer d.wg.Done()
	for {
		select {
		case <-d.exitCh:
			return
		case invocation := <-d.taskCh:
			select {
			case <-d.exitCh:
				return
			default:
			}
			if err := invocation.Run(); err != nil && !errors.Is(err, application.ErrNotInitialized) {
				log.Printf("[lockfree_timer] callback failed: %v", err)
			}
		}
	}
}
