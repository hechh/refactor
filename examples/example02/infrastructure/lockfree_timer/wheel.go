package lockfree_timer

import (
	"fmt"
	"math/bits"
	"sync/atomic"

	"example.com/ddd/timer/application"
)

type Wheel struct {
	size    int64
	mask    int64
	offset  int64
	cursor  int64
	buckets []*bucket
}

func NewWheel(size, offset int64) *Wheel {
	size = 1 << (bits.Len64(uint64(size)) - 1)
	buckets := make([]*bucket, size)
	for i := range buckets {
		buckets[i] = newBucket()
	}
	return &Wheel{size: size, mask: size - 1, offset: offset, buckets: buckets}
}

func (d *Wheel) Refresh(now int64) { atomic.StoreInt64(&d.cursor, now) }

func (d *Wheel) Get(now int64) *bucket {
	diff := (now >> d.offset) - (atomic.LoadInt64(&d.cursor) >> d.offset)
	if diff <= 0 || diff > d.size {
		return nil
	}
	return d.buckets[(now>>d.offset)&d.mask]
}

func (d *Wheel) String() string {
	return fmt.Sprintf("size=%d, mask=%d, offset=%d, cursor=%d", d.size, d.mask, d.offset, atomic.LoadInt64(&d.cursor))
}

// A bucket has one consumer (the ticker). Nodes are never reused while a
// producer may still hold them, avoiding the original pooled queue's ABA risk.
type node struct {
	next  atomic.Pointer[node]
	value application.Invocation
}

type bucket struct {
	head *node
	tail atomic.Pointer[node]
}

func newBucket() *bucket {
	sentinel := &node{}
	b := &bucket{head: sentinel}
	b.tail.Store(sentinel)
	return b
}

func (b *bucket) Push(value application.Invocation) {
	n := &node{value: value}
	previous := b.tail.Swap(n)
	previous.next.Store(n)
}

func (b *bucket) Pop() (application.Invocation, bool) {
	next := b.head.next.Load()
	if next == nil {
		return application.Invocation{}, false
	}
	value := next.value
	next.value = application.Invocation{}
	b.head = next
	return value, true
}
