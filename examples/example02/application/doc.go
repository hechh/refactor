// Package application contains timer use cases and their required ports.
// The explicit layer directories implement this example's requested DDD layout:
// domain owns state transitions; infrastructure provides timing wheels and assembly.
// No persistence or external protocol is involved, so no repository or
// presentation layer is needed.
//
// Construct a backend factory and a Clock, call Timer.Init, then register a Task.
// Each backend factory must return a fresh instance. Backend-specific settings
// belong to its constructor, not to this package. Task callbacks execute here;
// only domain.Task decides eligibility, repetition and the next deadline.
//
// Register each task once. Negative counts repeat indefinitely; zero disables
// execution. Cancel stops future executions without interrupting a running
// callback. The shared ID pointer is retained for compatibility: use Cancel or
// an atomic store of zero, never an unsynchronized write, while a task is active.
// Repetition uses completion time plus the interval, with millisecond precision.
//
// Close waits for running callbacks, including concurrent Close callers, and
// must be called outside a callback. Callbacks must return and must not panic.
// Registration and initialization are rejected during shutdown; initialization
// after shutdown uses a new backend. The optional process-wide service registry
// belongs to infrastructure/component; prefer explicit Timer injection.
package application
