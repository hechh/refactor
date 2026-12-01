package application

import (
	"time"

	"example.com/ddd/timer/domain"
)

// Task is the application's task handle. The callback stays outside the domain.
type Task struct {
	state *domain.Task
	run   func()
}

func NewTask(id *uint64, ttl time.Duration, times int32, f func(), now time.Time) *Task {
	return &Task{state: domain.NewTask(id, ttl, times, now), run: f}
}

func (d *Task) Cancel()          { d.state.Cancel() }
func (d *Task) IsEnable() bool   { return d.state.IsEnable() }
func (d *Task) GetTTL() int64    { return d.state.GetTTL() }
func (d *Task) GetExpire() int64 { return d.state.GetExpire() }
func (d *Task) String() string   { return d.state.String() }
