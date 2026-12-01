package timer_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.com/ddd/timer/domain"
)

func TestTaskExecutionRules(t *testing.T) {
	for _, tc := range []struct {
		name    string
		id      *uint64
		times   int32
		want    int
		repeats int
	}{
		{"missing ID", nil, 2, 0, 0},
		{"cancelled", new(uint64), 2, 0, 0},
		{"disabled", taskID(1), 0, 0, 0},
		{"finite", taskID(1), 2, 2, 1},
		{"unlimited", taskID(1), -1, 5, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			task := domain.NewTask(tc.id, 20*time.Millisecond, tc.times, time.UnixMilli(1000))
			if task.GetExpire() != 1020 {
				t.Fatal("wrong initial deadline")
			}
			repeats := 0
			for range 5 {
				if !task.Begin() {
					continue
				}
				calls++
				if task.Complete(2000) {
					repeats++
					if task.GetExpire() != 2020 {
						t.Fatal("repeat did not use completion time")
					}
				}
			}
			if calls != tc.want || repeats != tc.repeats {
				t.Fatalf("got %d executions and %d repeats, want %d and %d", calls, repeats, tc.want, tc.repeats)
			}
			_ = task.String()
		})
	}
}

func TestTaskGuardsFiniteCountUnderConcurrentDelivery(t *testing.T) {
	var calls atomic.Int32
	task := domain.NewTask(taskID(1), time.Second, 3, time.UnixMilli(0))
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if task.Begin() {
				calls.Add(1)
				task.Complete(1000)
			}
		}()
	}
	wg.Wait()
	// Concurrent attempts may be rejected while an execution is in progress.
	for task.Begin() {
		calls.Add(1)
		task.Complete(1000)
	}
	if calls.Load() != 3 {
		t.Fatalf("got %d callbacks, want 3", calls.Load())
	}
}

func TestTaskCancellationDuringCallbackStopsRepetition(t *testing.T) {
	id := uint64(1)
	task := domain.NewTask(&id, time.Second, -1, time.UnixMilli(0))
	if !task.Begin() {
		t.Fatal("enabled task did not start")
	}
	task.Cancel()
	if task.Complete(2000) || task.Begin() {
		t.Fatal("cancelled task requested another occurrence")
	}
}

func TestTaskRejectsOverlappingOrUnmatchedTransitions(t *testing.T) {
	task := domain.NewTask(taskID(1), time.Second, 2, time.UnixMilli(0))
	if task.Complete(1000) {
		t.Fatal("completion without execution was accepted")
	}
	if !task.Begin() || task.Begin() {
		t.Fatal("overlapping execution was accepted")
	}
	if !task.Complete(1000) {
		t.Fatal("first execution should repeat")
	}
	if task.Complete(1000) {
		t.Fatal("duplicate completion was accepted")
	}
	if !task.Begin() || task.Complete(2000) || task.Begin() {
		t.Fatal("finite execution count was not preserved")
	}
}

func taskID(value uint64) *uint64 { return &value }
