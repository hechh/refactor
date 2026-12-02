package logx

import (
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const (
	DefaultQueueSize         = 8192
	DefaultFlushBatch        = 200
	DefaultMaxSizeMB         = 100
	DefaultFlushInterval     = time.Second
	defaultEnqueueTimeout    = 100 * time.Millisecond
	maxArchiveSearchAttempts = 10000
)

type Config struct {
	Level         string
	Dir           string
	Filename      string
	Format        string
	Console       bool
	AddSource     bool
	QueueSize     int
	FlushInterval time.Duration
	FlushBatch    int
	RollInterval  string
	MaxSizeMB     int
	MaxBackups    int
	MaxAgeDays    int
	Compress      bool
}

func resolveConfig(cfg Config) (Config, slog.Level, error) {
	applyDefaults(&cfg)
	level, err := parseLevel(cfg.Level)
	if err != nil {
		return Config{}, 0, err
	}
	if cfg.RollInterval != "date" && cfg.RollInterval != "hour" {
		return Config{}, 0, fmt.Errorf("invalid log roll interval %q", cfg.RollInterval)
	}
	if cfg.Format != "text" && cfg.Format != "json" {
		return Config{}, 0, fmt.Errorf("invalid log format %q", cfg.Format)
	}
	return cfg, level, nil
}

func applyDefaults(cfg *Config) {
	if cfg.Level == "" {
		cfg.Level = "info"
	}
	if cfg.Dir == "" {
		cfg.Dir = "logs"
	}
	if cfg.Filename == "" {
		cfg.Filename = "service.log"
	}
	if cfg.MaxSizeMB <= 0 {
		cfg.MaxSizeMB = DefaultMaxSizeMB
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = DefaultQueueSize
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = DefaultFlushInterval
	}
	if cfg.FlushBatch <= 0 {
		cfg.FlushBatch = DefaultFlushBatch
	}
	if cfg.RollInterval == "" {
		cfg.RollInterval = "date"
	}
	if cfg.Format == "" {
		cfg.Format = "text"
	}
}

func parseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error", "err":
		return slog.LevelError, nil
	case "fatal":
		return LevelFatal, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level %q", raw)
	}
}
