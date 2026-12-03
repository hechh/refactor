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

type logSink struct {
	file           *rollingFile
	buffer         bytes.Buffer
	console        io.Writer
	format         string
	flushInterval  time.Duration
	flushBatch     int
	rollInterval   string
	period         string
	pending        int
	writeFailures  atomic.Uint64
	lastErr        error
	writeErr       error
	failureActive  bool
	retryAfter     time.Time
	droppedTotal   atomic.Uint64
	droppedPending uint64
}

func newLogSink(cfg Config, file *rollingFile) (*logSink, error) {
	sink := &logSink{
		file:          file,
		format:        cfg.Format,
		flushInterval: cfg.FlushInterval,
		flushBatch:    cfg.FlushBatch,
		rollInterval:  cfg.RollInterval,
		period:        periodKey(time.Now(), cfg.RollInterval),
	}
	if cfg.Console {
		sink.console = os.Stdout
	}
	if file.date != sink.period && file.size > 0 {
		if err := file.rotate(file.date); err != nil {
			return nil, fmt.Errorf("rotate stale log file: %w", err)
		}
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
	// Keep already buffered records; a failed disk must not exhaust process memory.
	if len(item.data) > maxBufferedBytes-s.buffer.Len() && !time.Now().Before(s.retryAfter) {
		s.flush()
	}
	if len(item.data) > maxBufferedBytes-s.buffer.Len() {
		s.droppedTotal.Add(1)
		s.droppedPending++
		return
	}
	_, _ = s.buffer.Write(item.data)
	s.pending++
	if (item.level >= slog.LevelError || s.pending >= s.flushBatch) && !time.Now().Before(s.retryAfter) {
		s.flush()
	}
}

func (s *logSink) takeDropped() uint64 {
	count := s.droppedPending
	s.droppedPending = 0
	return count
}

func (s *logSink) reportDropped(count uint64) bool {
	if count == 0 {
		return true
	}
	line := []byte(fmt.Sprintf("[%s][WARN ] log records dropped count=%d\n",
		time.Now().Local().Format("2006-01-02 15:04:05"), count))
	if s.format == "json" {
		line = []byte(fmt.Sprintf("{\"time\":%q,\"level\":\"WARN\",\"msg\":\"log records dropped\",\"count\":%d}\n",
			time.Now().Format(time.RFC3339Nano), count))
	}
	if len(line) > maxBufferedBytes-s.buffer.Len() {
		if time.Now().Before(s.retryAfter) {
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
	if time.Now().Before(s.retryAfter) {
		return
	}
	s.rotateAt(time.Now())
}

func (s *logSink) rotateAt(now time.Time) {
	nowPeriod := periodKey(now, s.rollInterval)
	if nowPeriod == s.period && !s.file.needsSizeRotation(int64(s.buffer.Len())) {
		return
	}
	s.flush()
	if s.buffer.Len() > 0 {
		return
	}
	if nowPeriod != s.period {
		if err := s.file.rotate(s.file.date); err != nil {
			s.recordError(err)
			return
		}
		s.period = nowPeriod
	} else if s.file.needsSizeRotation(0) {
		if err := s.file.rotate(s.file.date); err != nil {
			s.recordError(err)
			return
		}
	}
	if err := s.file.cleanup(); err != nil {
		s.recordError(err)
	}
}

func (s *logSink) flush() { s.flushTo(s.file.Write) }

func (s *logSink) flushTo(write func([]byte) (int, error)) {
	hadData := s.buffer.Len() > 0
	for s.buffer.Len() > 0 {
		data := s.buffer.Bytes()
		n, err := write(data)
		if n > 0 {
			s.buffer.Next(n)
		}
		if err != nil {
			s.recordWriteError(err)
			s.retryAfter = time.Now().Add(s.flushInterval)
			return
		}
		if n == 0 {
			s.recordWriteError(io.ErrShortWrite)
			s.retryAfter = time.Now().Add(s.flushInterval)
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

func periodKey(t time.Time, interval string) string {
	if interval == "hour" {
		return t.Format("2006010215")
	}
	return t.Format("20060102")
}
