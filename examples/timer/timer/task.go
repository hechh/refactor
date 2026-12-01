package timer

import "time"

type taskState uint8

const (
	taskPending taskState = iota
	taskRunning
	taskDone
	taskCanceled
)

// Task identifies one accepted schedule. Keep the pointer returned by After or
// Repeat; the value is not meant to be copied.
type Task struct {
	timer *Timer
	state taskState
	alarm *time.Timer
}

// Cancel stops future calls of the task and reports whether it stopped a task
// that had not ended. If a call already owns execution rights, Cancel neither
// waits for it nor interrupts it; that call may still run to completion, even
// if it has not started when Cancel returns.
func (task *Task) Cancel() bool {
	t := task.timer
	t.mu.Lock()
	defer t.mu.Unlock()
	switch task.state {
	case taskPending:
		task.discard()
		return true
	case taskRunning:
		task.state = taskCanceled
		delete(t.tasks, task)
		return true
	default:
		return false
	}
}

// arm must be called with the Timer's lock held.
func (task *Task) arm(deadline time.Time, interval time.Duration, remaining int, callback func()) {
	task.alarm = time.AfterFunc(time.Until(deadline), func() {
		task.run(interval, remaining, callback)
	})
}

// run claims an execution under the Timer's lock, runs the callback without
// the lock, and then either ends the task or arms its next execution.
func (task *Task) run(interval time.Duration, remaining int, callback func()) {
	t := task.timer
	t.mu.Lock()
	if task.state != taskPending {
		t.mu.Unlock()
		return
	}
	// Count the execution before releasing the lock so Close cannot return
	// while this callback is still able to run.
	task.state = taskRunning
	task.alarm = nil
	t.running++
	t.mu.Unlock()

	callback()
	returnedAt := time.Now()

	t.mu.Lock()
	defer t.mu.Unlock()
	t.running--
	switch {
	case task.state == taskCanceled || t.closed || remaining == 1:
		task.state = taskDone
		delete(t.tasks, task)
	default:
		if remaining > 1 {
			remaining--
		}
		task.state = taskPending
		task.arm(returnedAt.Add(interval), interval, remaining, callback)
	}
	t.cond.Broadcast()
}

// discard must be called with the Timer's lock held. Stopping the alarm is only
// an optimization: a timer function that has already woken must still claim
// execution under the lock.
func (task *Task) discard() {
	delete(task.timer.tasks, task)
	task.state = taskCanceled
	if task.alarm != nil {
		task.alarm.Stop()
		task.alarm = nil
	}
}
