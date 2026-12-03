// 白盒测试：需要控制投递队列及结束信号，精确触发拥塞与关闭分支。
package logx

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
)

func TestDeliveryFullQueueOnlyTimedOutWarningReachesStderr(t *testing.T) {
	logger := &delivery{queue: make(chan record, 1)}
	if err := logger.enqueue(t.Context(), slog.LevelInfo, []byte("accepted")); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	previous := os.Stderr
	os.Stderr = writer
	defer func() { os.Stderr = previous }()

	if err := logger.enqueue(t.Context(), slog.LevelInfo, []byte("low-priority\n")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := logger.enqueue(ctx, slog.LevelWarn, []byte("cancelled\n")); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消未返回上下文错误：%v", err)
	}
	if err := logger.enqueue(t.Context(), slog.LevelWarn, []byte("timed-out\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	if err != nil || string(got) != "timed-out\n" {
		t.Fatalf("降级输出=%q，错误=%v", got, err)
	}
	if logger.dropped() != 3 || len(logger.queue) != 1 || string((<-logger.queue).data) != "accepted" {
		t.Fatal("拥塞改变了已接收记录或丢弃计数")
	}
}

func TestEnqueueCopiesBytesBeforeSourceReuse(t *testing.T) {
	logger := &delivery{queue: make(chan record, 1)}
	data := []byte("original")
	if err := logger.enqueue(t.Context(), slog.LevelInfo, data); err != nil {
		t.Fatal(err)
	}
	copy(data, "replaced")
	if got := string((<-logger.queue).data); got != "original" {
		t.Fatalf("调用方复用了已提交的日志缓冲：%q", got)
	}
}
