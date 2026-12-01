package timer_test

import (
	"testing"

	"example.com/ddd/timer/application"
	"example.com/ddd/timer/infrastructure/taskwheel"
)

func TestTaskwheelTimer(t *testing.T) {
	testBackend(t, func() application.ITimer { return taskwheel.NewTimer() })
}
