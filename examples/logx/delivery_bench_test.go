// 白盒基准：以进程内消费者替换文件输出，需要访问未导出的编码与队列入口。
package logx

import (
	"context"
	"io"
	"log/slog"
	"runtime"
	"testing"
)

func BenchmarkLogxConcurrent(b *testing.B) {
	d := &delivery{queue: make(chan record, 8192)}
	var level slog.LevelVar
	level.Set(slog.LevelInfo)
	entry := slog.New(&asyncHandler{deliver: d.enqueue, format: "json", options: slog.HandlerOptions{Level: &level}}).With("component", "benchmark")
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for item := range d.queue {
			_, _ = io.Discard.Write(item.data)
		}
	}()
	entry.InfoContext(context.Background(), "warm-up", "value", 42)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			entry.Info("benchmark", "value", 42)
		}
	})
	b.StopTimer()
	close(d.queue)
	<-drained
	b.ReportMetric(float64(d.dropped())/float64(b.N), "drops/op")
	b.ReportMetric(float64(runtime.GOMAXPROCS(0)), "gomaxprocs")
}
