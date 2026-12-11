package auth

import (
	"context"
	"time"

	"platform-admin/framework/secure"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

var (
	ErrUsernameTaken   = uerror.New(int32(pb.ErrorCode_ERROR_CODE_USERNAME_CONFLICT), "用户名已存在")
	ErrUserMissing     = uerror.New(int32(pb.ErrorCode_ERROR_CODE_INVALID_CREDENTIALS), "用户不存在")
	ErrRefreshRequired = uerror.New(int32(pb.ErrorCode_ERROR_CODE_REFRESH_TOKEN_REQUIRED), "缺少刷新令牌")
	ErrRefreshInvalid  = uerror.New(int32(pb.ErrorCode_ERROR_CODE_REFRESH_TOKEN_INVALID), "刷新令牌无效")
	ErrRefreshExpired  = uerror.New(int32(pb.ErrorCode_ERROR_CODE_REFRESH_TOKEN_EXPIRED), "刷新令牌到期")
	ErrRefreshReused   = uerror.New(int32(pb.ErrorCode_ERROR_CODE_REFRESH_TOKEN_REUSED), "刷新令牌已轮换")
)

// Store 原子提交当前版本的账号和安全状态，不暴露底层存储实现。
type Store interface {
	secure.ISessionResolver
	secure.IAdmissionStore
	CreateUser(context.Context, *pb.UserModel) error
	FindUser(context.Context, string) (*pb.UserModel, error)
	GetUser(context.Context, string) (*pb.UserModel, error)
	CreateSession(context.Context, *pb.SessionModel, *pb.RefreshTokenModel) error
	RotateRefresh(context.Context, string, string, [32]byte, [32]byte, time.Duration) (secure.Session, error)
	RevokeSession(context.Context, string, string) error
}

// StoreConfig 定义安全存储内统一使用的时钟和窗口。
type StoreConfig struct {
	Now                                         func() time.Time
	IdleTTL, WindowPast, WindowFuture, NonceTTL time.Duration
}
