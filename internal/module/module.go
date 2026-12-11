package module

import "platform-admin/framework/handler"

// IModule 声明模块名和启动期路由注册，不暴露底层引擎。
type IModule interface {
	Name() string
	Register(handler.Registration) error
}
