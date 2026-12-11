package lifecycle

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type recordComponent struct {
	name  string
	start func(context.Context) error
	stop  func(context.Context) error
}

func (c recordComponent) Name() string                    { return c.name }
func (c recordComponent) Start(ctx context.Context) error { return c.start(ctx) }
func (c recordComponent) Stop(ctx context.Context) error  { return c.stop(ctx) }

func TestManagerRun(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failStart bool
		want      []string
	}{
		{"fatal with independent cleanup", false, []string{"start A", "start B", "start C", "stop C", "stop B", "stop A"}},
		{"failed start rolls back prefix", true, []string{"start A", "start B", "start C", "stop B", "stop A"}},
	} {
		t.Run("[BR-12/AC-13] "+tc.name, func(t *testing.T) {
			manager := NewManager(100 * time.Millisecond)
			failure := errors.New("root failure")
			closeFailure := errors.New("close failure")
			fatal := make(chan error, 1)
			fatal <- failure
			var calls []string
			for _, name := range []string{"A", "B", "C"} {
				component := recordComponent{name: name, start: func(context.Context) error {
					calls = append(calls, "start "+name)
					if name == "C" && tc.failStart {
						return failure
					}
					return nil
				}, stop: func(ctx context.Context) error {
					calls = append(calls, "stop "+name)
					if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
						t.Error("cleanup context must be fresh and bounded")
					}
					if name == "B" {
						return closeFailure
					}
					return nil
				}}
				if err := manager.Register(component); err != nil {
					t.Fatal(err)
				}
			}
			if err := manager.Run(context.Background(), fatal); !errors.Is(err, failure) || !errors.Is(err, closeFailure) {
				t.Fatalf("root and stop errors not joined: %v", err)
			}
			if !reflect.DeepEqual(calls, tc.want) {
				t.Fatalf("order = %v; want %v", calls, tc.want)
			}
		})
	}
}

func TestManagerRegistration(t *testing.T) {
	t.Run("[BR-12/AC-13] invalid or duplicate name", func(t *testing.T) {
		manager := NewManager(time.Second)
		if err := manager.Register(recordComponent{name: " "}); err == nil {
			t.Fatal("blank name accepted")
		}
		if err := manager.Register(recordComponent{name: "A"}); err != nil {
			t.Fatal(err)
		}
		if err := manager.Register(recordComponent{name: "A"}); err == nil {
			t.Fatal("duplicate name accepted")
		}
	})
}

func TestManagerCancellation(t *testing.T) {
	t.Run("[BR-12/AC-13] timed-out stop does not prevent following cleanup", func(t *testing.T) {
		manager := NewManager(time.Millisecond)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var stopped bool
		first := recordComponent{name: "first", start: func(context.Context) error { return nil }, stop: func(ctx context.Context) error {
			stopped = ctx.Err() == nil
			return ctx.Err()
		}}
		second := recordComponent{name: "second", start: func(context.Context) error { cancel(); return nil }, stop: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}}
		for _, component := range []recordComponent{first, second} {
			if err := manager.Register(component); err != nil {
				t.Fatal(err)
			}
		}
		if err := manager.Run(ctx, nil); !errors.Is(err, context.DeadlineExceeded) || !stopped {
			t.Fatalf("shutdown timeout or continued cleanup missing: %v", err)
		}
		if err := manager.Register(recordComponent{name: "late"}); err == nil {
			t.Fatal("late registration accepted")
		}
		if err := manager.Run(context.Background(), nil); err == nil {
			t.Fatal("second run accepted")
		}
	})
}
