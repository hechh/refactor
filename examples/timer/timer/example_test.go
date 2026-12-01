package timer_test

import (
	"fmt"
	"time"

	"example.com/ddd/example04/timer"
)

func ExampleTimer() {
	tm := timer.New()
	defer tm.Close()

	never, err := tm.After(time.Hour, func() { fmt.Println("never runs") })
	if err != nil {
		panic(err)
	}
	fmt.Println("pending canceled:", never.Cancel())

	ticks := make(chan struct{}, 2)
	if _, err := tm.Repeat(time.Millisecond, 2, func() { ticks <- struct{}{} }); err != nil {
		panic(err)
	}
	<-ticks
	<-ticks
	fmt.Println("repeated callback ran twice")

	// Output:
	// pending canceled: true
	// repeated callback ran twice
}
