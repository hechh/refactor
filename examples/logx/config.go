package logx

import "time"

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
