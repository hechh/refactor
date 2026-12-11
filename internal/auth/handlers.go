package auth

import (
	"errors"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
	"platform-admin/framework/middleware"
	"platform-admin/framework/secure"
	"platform-admin/protobuf/pb"
)

func (m *Module) register(c *gin.Context, req *pb.RegisterReq, rsp *pb.RegisterRsp) error {
	user, err := m.service.Register(c.Request.Context(), req.GetUsername(), req.GetPassword(), req.GetDisplayName())
	if err == nil {
		rsp.UserId = user
	}
	return err
}

func (m *Module) login(c *gin.Context, req *pb.LoginReq, rsp *pb.LoginRsp) error {
	credentials, err := m.service.Login(c.Request.Context(), req.GetUsername(), req.GetPassword())
	if err != nil {
		var throttle ThrottledError
		if errors.As(err, &throttle) {
			middleware.SetRetryAfter(c, throttle.RetryAfter)
		}
		return err
	}
	ttl := credentials.AbsoluteExpiresAt.Sub(m.now())
	if err := secure.SetCookies(c.Writer, ttl, secure.CookieValuePair{Cookie: m.session, Value: credentials.SessionCookie},
		secure.CookieValuePair{Cookie: m.refresh, Value: credentials.RefreshCookie}); err != nil {
		return handler.ErrInternal
	}
	rsp.AccessToken, rsp.ExpiresIn, rsp.SigningKey = credentials.AccessToken, credentials.ExpiresIn, credentials.SigningKey
	return nil
}

func (m *Module) refreshSession(c *gin.Context, _ *pb.RefreshReq, rsp *pb.RefreshRsp) error {
	id, ok := secure.IdentityOf(c)
	if !ok {
		return handler.ErrAdmission
	}
	value, ok := secure.CookieValue(c.Request, m.refresh.Name)
	if !ok {
		return ErrRefreshRequired
	}
	credentials, err := m.service.Refresh(c.Request.Context(), id, value)
	if err != nil {
		switch {
		case errors.Is(err, ErrRefreshReused), secure.ShouldClearSessionCookies(err):
			m.clear(c)
		case errors.Is(err, ErrRefreshExpired):
			m.refresh.Clear(c.Writer)
		}
		return err
	}
	if err := m.refresh.Set(c.Writer, credentials.RefreshCookie, credentials.AbsoluteExpiresAt.Sub(m.now())); err != nil {
		return handler.ErrInternal
	}
	rsp.AccessToken, rsp.ExpiresIn, rsp.SigningKey = credentials.AccessToken, credentials.ExpiresIn, credentials.SigningKey
	return nil
}

func (m *Module) logout(c *gin.Context, _ *pb.LogoutReq, _ *pb.LogoutRsp) error {
	id, ok := secure.IdentityOf(c)
	if !ok {
		return handler.ErrAdmission
	}
	err := m.service.Logout(c.Request.Context(), id)
	if err == nil || secure.ShouldClearSessionCookies(err) {
		m.clear(c)
	}
	return err
}

func (m *Module) me(c *gin.Context, _ *pb.MeReq, rsp *pb.MeRsp) error {
	id, ok := secure.IdentityOf(c)
	if !ok {
		return handler.ErrAdmission
	}
	user, err := m.service.Me(c.Request.Context(), id)
	if err != nil {
		return err
	}
	rsp.UserId, rsp.Username, rsp.DisplayName, rsp.SessionId = user.GetUserId(), user.GetUsername(), user.GetDisplayName(), id.SessionID
	return nil
}

func (m *Module) clear(c *gin.Context) { m.session.Clear(c.Writer); m.refresh.Clear(c.Writer) }
