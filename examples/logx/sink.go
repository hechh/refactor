package logx

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

type rollingFile struct {
	path       string
	dir        string
	base       string
	ext        string
	maxBytes   int64
	maxBackups int
	maxAgeDays int
	compress   bool
	interval   string
	file       *os.File
	size       int64
	date       string
	rollIndex  int
}

func newRollingFile(cfg Config) (*rollingFile, error) {
	ext := filepath.Ext(cfg.Filename)
	base := strings.TrimSuffix(cfg.Filename, ext)
	path := filepath.Join(cfg.Dir, cfg.Filename)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("stat log file: %w", err)
	}
	date := periodKey(time.Now(), cfg.RollInterval)
	if info.Size() > 0 {
		date = periodKey(info.ModTime(), cfg.RollInterval)
	}
	return &rollingFile{
		path: path, dir: cfg.Dir, base: base, ext: ext,
		maxBytes:   int64(cfg.MaxSizeMB) * 1024 * 1024,
		maxBackups: cfg.MaxBackups, maxAgeDays: cfg.MaxAgeDays, compress: cfg.Compress,
		interval: cfg.RollInterval, file: file, size: info.Size(), date: date,
	}, nil
}

func (f *rollingFile) Write(data []byte) (int, error) {
	if f.file == nil {
		if err := f.reopen(); err != nil {
			return 0, err
		}
	}
	n, err := f.file.Write(data)
	f.size += int64(n)
	return n, err
}

func (f *rollingFile) reopen() error {
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return err
	}
	f.file = file
	f.size = info.Size()
	return nil
}

func (f *rollingFile) needsSizeRotation(extra int64) bool {
	return f.maxBytes > 0 && f.size+extra >= f.maxBytes
}

func (f *rollingFile) rotate(date string) error {
	if f.size == 0 {
		if f.file == nil {
			if err := f.reopen(); err != nil {
				return err
			}
		}
		f.date = periodKey(time.Now(), f.interval)
		return nil
	}
	if f.file != nil {
		if err := f.file.Close(); err != nil {
			_ = f.reopen()
			return err
		}
		f.file = nil
	}
	archive, err := f.nextArchive(date)
	if err != nil {
		_ = f.reopen()
		return err
	}
	if err := os.Rename(f.path, archive); err != nil {
		_ = f.reopen()
		return err
	}
	if f.compress {
		if err := compressFile(archive); err != nil {
			_ = f.reopen()
			return err
		}
	}
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_TRUNC|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		_ = f.reopen()
		return err
	}
	f.file = file
	f.size = 0
	f.date = periodKey(time.Now(), f.interval)
	return nil
}

func (f *rollingFile) nextArchive(date string) (string, error) {
	for attempts := 0; attempts < maxArchiveSearchAttempts; attempts++ {
		name := fmt.Sprintf("%s_%s_%d%s", f.base, date, f.rollIndex, f.ext)
		f.rollIndex++
		path := filepath.Join(f.dir, name)
		if _, err := os.Stat(path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if _, err := os.Stat(path + ".gz"); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("archive name space exhausted for %s", date)
}

func (f *rollingFile) cleanup() error {
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		return err
	}
	cutoff := time.Now().AddDate(0, 0, -f.maxAgeDays)
	type backup struct {
		entry   os.DirEntry
		modTime time.Time
	}
	var backups []backup
	var firstErr error
	prefix := f.base + "_"
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if !strings.HasSuffix(entry.Name(), f.ext) && !strings.HasSuffix(entry.Name(), f.ext+".gz") {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		if f.maxAgeDays > 0 && info.ModTime().Before(cutoff) {
			if err := os.Remove(filepath.Join(f.dir, entry.Name())); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			}
			continue
		}
		backups = append(backups, backup{entry: entry, modTime: info.ModTime()})
	}
	if f.maxBackups > 0 && len(backups) > f.maxBackups {
		for len(backups) > f.maxBackups {
			oldest := 0
			for i := 1; i < len(backups); i++ {
				if backups[i].modTime.Before(backups[oldest].modTime) {
					oldest = i
				}
			}
			if err := os.Remove(filepath.Join(f.dir, backups[oldest].entry.Name())); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			}
			backups = append(backups[:oldest], backups[oldest+1:]...)
		}
	}
	return firstErr
}

func (f *rollingFile) Close() error {
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}

func compressFile(path string) error {
	input, err := os.Open(path)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.Create(path + ".gz")
	if err != nil {
		return err
	}
	writer := gzip.NewWriter(output)
	_, copyErr := io.Copy(writer, input)
	closeErr := writer.Close()
	fileCloseErr := output.Close()
	if copyErr != nil {
		_ = os.Remove(path + ".gz")
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(path + ".gz")
		return closeErr
	}
	if fileCloseErr != nil {
		_ = os.Remove(path + ".gz")
		return fileCloseErr
	}
	return os.Remove(path)
}

type logSink struct {
	now            func() time.Time
	writeFile      func([]byte) (int, error)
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
		now:           time.Now,
		writeFile:     file.Write,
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
	if s.now().Before(s.retryAfter) {
		return
	}
	nowPeriod := periodKey(s.now(), s.rollInterval)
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

func periodKey(t time.Time, interval string) string {
	if interval == "hour" {
		return t.Format("2006010215")
	}
	return t.Format("20060102")
}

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
