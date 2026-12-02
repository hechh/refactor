package logx

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync/atomic"
	"time"
)

type sinkFile interface {
	io.WriteCloser
	RotateStale(time.Time) error
	NeedsRotation(time.Time, int64) bool
	Rotate(time.Time) error
	Cleanup(time.Time) error
}

type logSink struct {
	now           func() time.Time
	writeFile     func([]byte) (int, error)
	file          sinkFile
	buffer        bytes.Buffer
	console       io.Writer
	format        string
	flushInterval time.Duration
	flushBatch    int

	pending        int
	writeFailures  atomic.Uint64
	lastErr        error
	writeErr       error
	failureActive  bool
	retryAfter     time.Time
	droppedTotal   atomic.Uint64
	droppedPending uint64
}

func newLogSink(cfg Config, file sinkFile, now time.Time) (*logSink, error) {
	sink := &logSink{
		now:           time.Now,
		writeFile:     file.Write,
		file:          file,
		format:        cfg.Format,
		flushInterval: cfg.FlushInterval,
		flushBatch:    cfg.FlushBatch,
	}
	if cfg.Console {
		sink.console = os.Stdout
	}
	if err := file.RotateStale(now); err != nil {
		return nil, fmt.Errorf("rotate stale log file: %w", err)
	}
	return sink, nil
}

func (s *logSink) write(item record) {
	s.rotateIfNeeded()
	if s.console != nil {
		if _, err := s.console.Write(item.data); err != nil {
			s.recordError(err)
		}
	}
	// 保留已缓冲的记录，避免文件持续写入失败时耗尽内存。
	if len(item.data) > maxBufferedBytes-s.buffer.Len() && !s.now().Before(s.retryAfter) {
		s.flush()
	}
	if len(item.data) > maxBufferedBytes-s.buffer.Len() {
		s.droppedTotal.Add(1)
		s.droppedPending++
		return
	}
	_, _ = s.buffer.Write(item.data)
	s.pending++
	if (item.level >= slog.LevelError || s.pending >= s.flushBatch) && !s.now().Before(s.retryAfter) {
		s.flush()
	}
}

func (s *logSink) reportDropped(count uint64) bool {
	if count == 0 {
		return true
	}
	line := []byte(fmt.Sprintf("[%s][WARN ] log records dropped count=%d\n",
		s.now().Local().Format("2006-01-02 15:04:05"), count))
	if s.format == "json" {
		line = []byte(fmt.Sprintf("{\"time\":%q,\"level\":\"WARN\",\"msg\":\"log records dropped\",\"count\":%d}\n",
			s.now().Format(time.RFC3339Nano), count))
	}
	if len(line) > maxBufferedBytes-s.buffer.Len() {
		if s.now().Before(s.retryAfter) {
			return false
		}
		s.flush()
		if len(line) > maxBufferedBytes-s.buffer.Len() {
			return false
		}
	}
	s.write(record{level: slog.LevelWarn, data: line})
	return true
}

func (s *logSink) rotateIfNeeded() {
	now := s.now()
	if now.Before(s.retryAfter) || !s.file.NeedsRotation(now, int64(s.buffer.Len())) {
		return
	}
	s.flush()
	if s.buffer.Len() > 0 || now.Before(s.retryAfter) {
		return
	}
	if s.file.NeedsRotation(now, 0) {
		if err := s.file.Rotate(now); err != nil {
			s.recordError(err)
			return
		}
	}
	if err := s.file.Cleanup(now); err != nil {
		s.recordError(err)
	}
}

func (s *logSink) flush() {
	hadData := s.buffer.Len() > 0
	for s.buffer.Len() > 0 {
		data := s.buffer.Bytes()
		n, err := s.writeFile(data)
		if n > 0 {
			s.buffer.Next(n)
		}
		if err != nil {
			s.recordWriteError(err)
			s.retryAfter = s.now().Add(s.flushInterval)
			return
		}
		if n == 0 {
			s.recordWriteError(io.ErrShortWrite)
			s.retryAfter = s.now().Add(s.flushInterval)
			return
		}
	}
	s.pending = 0
	if hadData {
		s.writeErr = nil
		s.failureActive = s.lastErr != nil
		s.retryAfter = time.Time{}
	}
}

func (s *logSink) close() {
	s.flush()
	if err := s.file.Close(); err != nil {
		s.recordError(err)
	}
}

func (s *logSink) recordError(err error) {
	if err == nil {
		return
	}
	s.lastErr = err
	s.reportError(err)
}

func (s *logSink) recordWriteError(err error) {
	s.writeErr = err
	s.reportError(err)
}

func (s *logSink) reportError(err error) {
	s.writeFailures.Add(1)
	if !s.failureActive {
		s.failureActive = true
		_, _ = fmt.Fprintf(os.Stderr, "logger output failed: %v\n", err)
	}
}

func (s *logSink) err() error { return errors.Join(s.lastErr, s.writeErr) }

func (s *logSink) run(a *admission, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case item, ok := <-a.records():
			if !ok {
				s.flush()
				s.reportPendingDrops(a)
				s.close()
				return
			}
			a.signalSpace()
			s.write(item)
		case <-ticker.C:
			s.tick(a)
		}
	}
}

func (s *logSink) tick(a *admission) {
	s.rotateIfNeeded()
	if s.now().Before(s.retryAfter) {
		return
	}
	s.reportPendingDrops(a)
	if !s.now().Before(s.retryAfter) {
		s.flush()
	}
}

func (s *logSink) reportPendingDrops(a *admission) {
	admissionDrops := a.takePending()
	if s.reportDropped(admissionDrops + s.droppedPending) {
		s.droppedPending = 0
	} else {
		a.restorePending(admissionDrops)
	}
}
