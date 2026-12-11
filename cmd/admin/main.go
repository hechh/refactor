package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"platform-admin/internal/bootstrap"
	"platform-admin/internal/config"
)

func main() {
	path := flag.String("config", "assets/local/config.yaml", "path to the application YAML configuration")
	flag.Parse()
	if err := run(context.Background(), *path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, path string) error {
	cfg, err := config.Load(ctx, path)
	if err != nil {
		return err
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Logging.Level)); err != nil {
		return err
	}
	opts := &slog.HandlerOptions{Level: level}
	var sink slog.Handler
	if cfg.Logging.Format == "text" {
		sink = slog.NewTextHandler(os.Stderr, opts)
	} else {
		sink = slog.NewJSONHandler(os.Stderr, opts)
	}
	app, err := bootstrap.New(cfg, slog.New(sink))
	if err != nil {
		return err
	}
	return app.Run(ctx)
}
