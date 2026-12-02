package rollingfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxArchiveSearchAttempts = 10000

type Options struct {
	Dir          string
	Filename     string
	MaxSizeMB    int
	MaxBackups   int
	MaxAgeDays   int
	Compress     bool
	RollInterval string
}

type File struct {
	path            string
	dir             string
	base            string
	ext             string
	maxBytes        int64
	maxBackups      int
	maxAgeDays      int
	compress        bool
	interval        string
	file            *os.File
	size            int64
	period          string
	rollIndex       int
	statArchive     func(string) (os.FileInfo, error)
	renameArchive   func(string, string) error
	compressArchive func(string) error
}

func Open(cfg Options, now time.Time) (*File, error) {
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
	period := periodKey(now, cfg.RollInterval)
	if info.Size() > 0 {
		period = periodKey(info.ModTime(), cfg.RollInterval)
	}
	return &File{
		path: path, dir: cfg.Dir, base: base, ext: ext,
		maxBytes:   int64(cfg.MaxSizeMB) * 1024 * 1024,
		maxBackups: cfg.MaxBackups, maxAgeDays: cfg.MaxAgeDays, compress: cfg.Compress,
		interval: cfg.RollInterval, file: file, size: info.Size(), period: period,
		statArchive: os.Stat, renameArchive: os.Rename,
		compressArchive: func(path string) error { return compressFile(path, localGzipOps()) },
	}, nil
}

func (f *File) Write(data []byte) (int, error) {
	if f.file == nil {
		if err := f.reopen(); err != nil {
			return 0, err
		}
	}
	n, err := f.file.Write(data)
	f.size += int64(n)
	return n, err
}

func (f *File) reopen() error {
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

func (f *File) needsSizeRotation(extra int64) bool {
	return f.maxBytes > 0 && f.size+extra >= f.maxBytes
}

func (f *File) NeedsRotation(now time.Time, pendingBytes int64) bool {
	return f.period != periodKey(now, f.interval) || f.needsSizeRotation(pendingBytes)
}

func (f *File) RotateStale(now time.Time) error {
	if f.size > 0 && f.period != periodKey(now, f.interval) {
		return f.Rotate(now)
	}
	return nil
}

func (f *File) Rotate(now time.Time) error {
	if f.size == 0 {
		if f.file == nil {
			if err := f.reopen(); err != nil {
				return err
			}
		}
		f.period = periodKey(now, f.interval)
		return nil
	}
	if err := f.Close(); err != nil {
		return errors.Join(err, f.reopen())
	}
	archive, err := f.nextArchive(f.period)
	if err != nil {
		return errors.Join(err, f.reopen())
	}
	if err := f.renameArchive(f.path, archive); err != nil {
		return errors.Join(err, f.reopen())
	}
	// 原活动文件已移走，压缩失败也不能再让后续记录归入旧周期。
	f.period = periodKey(now, f.interval)
	if f.compress {
		return errors.Join(f.compressArchive(archive), f.reopen())
	}
	return f.reopen()
}

func (f *File) nextArchive(date string) (string, error) {
	for attempts := 0; attempts < maxArchiveSearchAttempts; attempts++ {
		name := fmt.Sprintf("%s_%s_%d%s", f.base, date, f.rollIndex, f.ext)
		f.rollIndex++
		path := filepath.Join(f.dir, name)
		if _, err := f.statArchive(path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if _, err := f.statArchive(path + ".gz"); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("archive name space exhausted for %s", date)
}

func (f *File) Cleanup(now time.Time) error {
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		return err
	}
	cutoff := now.AddDate(0, 0, -f.maxAgeDays)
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

func (f *File) Close() error {
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}

func periodKey(t time.Time, interval string) string {
	if interval == "hour" {
		return t.Format("2006010215")
	}
	return t.Format("20060102")
}
