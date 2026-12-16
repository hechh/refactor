// Command admin 是管理后台的唯一可执行入口：加载配置、调用组合根装配并触发受管生命周期运行。
// 入口不承载路由、业务规则或工具函数，也不直接启停任何已注册组件。
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"

	"platform-admin/framework/packet"
	"platform-admin/internal/bootstrap"
	"platform-admin/internal/config"
	"platform-admin/pkg/uerror"
)

const _CONFIG_PATH_ENV = "ADMIN_BACKEND_CONFIG"

func main() {
	gin.SetMode(gin.ReleaseMode)
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	if err := run(logger); err != nil {
		logger.Error("管理后台进程退出失败", "error", err)
		os.Exit(1)
	}
}

// run 完成配置加载、组合根装配和信号驱动的生命周期运行。
func run(logger *slog.Logger) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	app, err := bootstrap.Build(context.Background(), bootstrap.BuildOptions{
		Config: cfg,
		Logger: logger,
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("管理后台启动")
	if err := app.Run(ctx); err != nil {
		return err
	}
	logger.Info("管理后台已停止")
	return nil
}

// configPath 从 -config 参数或 ADMIN_BACKEND_CONFIG 环境变量取得配置路径；不提供隐式默认路径。
func configPath() (string, error) {
	path := flag.String("config", "", "配置文件路径；未指定时读取 ADMIN_BACKEND_CONFIG")
	flag.Parse()
	if value := strings.TrimSpace(*path); value != "" {
		return value, nil
	}
	if value := strings.TrimSpace(os.Getenv(_CONFIG_PATH_ENV)); value != "" {
		return value, nil
	}
	return "", uerror.New(packet.ErrorCode_UNKNOWN, "未指定配置文件路径: 请使用 -config 或 ADMIN_BACKEND_CONFIG")
}
