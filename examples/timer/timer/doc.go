// Package timer runs callbacks on a schedule inside one process.
//
// After accepts a single call; Repeat accepts a fixed or unbounded number of
// calls. A duration is a lower bound on waiting, never a deadline. The first
// call of a task waits from the moment the schedule is accepted; each later
// call waits from the moment the preceding call returns. A slow callback
// therefore delays the next call instead of causing overlap or a catch-up
// burst. Tasks are independent: one blocked callback does not hold up another
// task, and calls from different tasks may run in any order.
//
// A Task handle can stop its own schedule. Cancel returns whether it stopped
// an unfinished task; it does not wait for a call that already owns execution
// rights, and such a call is allowed to finish. Close ends the Timer: it
// rejects new schedules with ErrClosed, discards tasks that do not own
// execution rights, and blocks until calls that do have returned. Callbacks
// must return normally and must not call Close on their own Timer.
package timer
