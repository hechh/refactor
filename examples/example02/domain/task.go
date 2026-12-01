package domain

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// Task owns execution eligibility, repetition count and the next deadline.
type Task struct {
	mu      sync.Mutex
	id      *uint64
	ttlMs   int64
	times   int32
	expire  int64
	running bool
}

// Negative times means unlimited repetitions; zero means disabled.
// The caller supplies time so the domain never reads the system clock.
func NewTask(id *uint64, ttl time.Duration, times int32, now time.Time) *Task {
	ttlMs := int64(ttl / time.Millisecond)
	return &Task{id: id, ttlMs: ttlMs, times: times, expire: now.UnixMilli() + ttlMs}
}

func (d *Task) String() string {
	var id uint64
	if d.id != nil {
		id = atomic.LoadUint64(d.id)
	}
	return fmt.Sprintf("id=%d, ttlMs=%d, times=%d, expire=%d", id, d.ttlMs, atomic.LoadInt32(&d.times), d.GetExpire())
}

func (d *Task) IsEnable() bool {
	return d.id != nil && atomic.LoadUint64(d.id) > 0 && atomic.LoadInt32(&d.times) != 0
}

func (d *Task) GetTTL() int64    { return d.ttlMs }
func (d *Task) GetExpire() int64 { return atomic.LoadInt64(&d.expire) }

// Begin reserves one execution without performing work outside the aggregate.
func (d *Task) Begin() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.running || !d.IsEnable() {
		return false
	}
	d.running = true
	return true
}

// Complete applies fixed-delay repetition using the supplied completion time.
func (d *Task) Complete(now int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.running {
		return false
	}
	d.running = false
	if atomic.LoadInt32(&d.times) > 0 {
		atomic.AddInt32(&d.times, -1)
	}
	if !d.IsEnable() {
		return false
	}
	atomic.StoreInt64(&d.expire, now+d.ttlMs)
	return true
}

// Cancel preserves the existing shared ID token convention.
func (d *Task) Cancel() {
	if d.id != nil {
		atomic.StoreUint64(d.id, 0)
	}
}
