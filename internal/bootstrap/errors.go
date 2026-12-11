package bootstrap

import (
	"errors"

	"github.com/gin-gonic/gin"

	"platform-admin/framework/handler"
	"platform-admin/framework/middleware"
	"platform-admin/framework/secure"
	"platform-admin/internal/contract/httperror"
	"platform-admin/pkg/uerror"
)

var mapProtocolError = httperror.NewMapper(httperror.Causes{
	InvalidRequest:   handler.ErrInvalidRequest,
	InvalidTarget:    secure.ErrInvalidTarget,
	BodyTooLarge:     handler.ErrBodyTooLarge,
	ContentType:      handler.ErrContentType,
	SessionRequired:  secure.ErrSessionRequired,
	SessionInvalid:   secure.ErrSessionInvalid,
	SessionExpired:   secure.ErrSessionExpired,
	AccessRequired:   secure.ErrAccessRequired,
	AccessInvalid:    secure.ErrAccessInvalid,
	AccessExpired:    secure.ErrAccessExpired,
	SignatureInvalid: secure.ErrSignatureInvalid,
	Timestamp:        secure.ErrTimestamp,
	Nonce:            secure.ErrNonce,
	RequestExpired:   secure.ErrRequestExpired,
	Replay:           secure.ErrReplay,
	RateLimited:      middleware.ErrRateLimited,
	Origin:           secure.ErrOrigin,
	CSRFHeader:       secure.ErrCSRFHeader,
	Admission:        handler.ErrAdmission,
	StoreUnavailable: secure.ErrStoreUnavailable,
	RequestID:        middleware.ErrRequestID,
})

// mapError 注入框架技术原因；业务错误的非零码只作白名单检查。
func mapError(err error) handler.ResponseError {
	var known *uerror.UError
	var code int32
	if errors.As(err, &known) && known != nil && known.GetCode() != uerror.INTERNAL_FAILURE_CODE {
		code = known.GetCode()
	}
	status, publicCode, message := mapProtocolError(err, code)
	return handler.ResponseError{Status: status, Code: publicCode, Message: message}
}

func respondError(c *gin.Context, failure handler.ResponseError) {
	envelope := httperror.Envelope(failure.Code, failure.Message, middleware.ID(c))
	handler.WriteFailure(c, envelope, failure.Status)
}
