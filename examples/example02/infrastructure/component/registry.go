package component

import (
	"sync/atomic"

	"example.com/ddd/timer/application"
)

// Optional process-wide entry point; explicit injection is preferred.
var object atomic.Pointer[application.Timer]

func SetObject(oj *application.Timer) { object.Store(oj) }
func GetObject() *application.Timer   { return object.Load() }

func Register(task *application.Task) error {
	if obj := GetObject(); obj != nil {
		return obj.Register(task)
	}
	return application.ErrNotInitialized
}

func Close() {
	if obj := object.Load(); obj != nil {
		obj.Close()
		ClearObject(obj)
	}
}

// ClearObject detaches only the expected service, preserving a replacement.
func ClearObject(obj *application.Timer) { object.CompareAndSwap(obj, nil) }
