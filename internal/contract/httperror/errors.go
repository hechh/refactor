package httperror

import (
	"errors"
	"net/http"

	"google.golang.org/protobuf/proto"

	"platform-admin/protobuf/pb"
)

// Causes 由调用方注入可公开映射的技术失败；协议契约不依赖框架。
type Causes struct {
	InvalidRequest   error
	InvalidTarget    error
	BodyTooLarge     error
	ContentType      error
	SessionRequired  error
	SessionInvalid   error
	SessionExpired   error
	AccessRequired   error
	AccessInvalid    error
	AccessExpired    error
	SignatureInvalid error
	Timestamp        error
	Nonce            error
	RequestExpired   error
	Replay           error
	RateLimited      error
	Origin           error
	CSRFHeader       error
	Admission        error
	StoreUnavailable error
	RequestID        error
}

type rule struct {
	cause error
	code  pb.ErrorCode
}

type publicMessage struct {
	status  int
	message string
}

var messages = map[pb.ErrorCode]publicMessage{
	pb.ErrorCode_ERROR_CODE_INVALID_REQUEST:            {status: http.StatusBadRequest, message: "Invalid request"},
	pb.ErrorCode_ERROR_CODE_WEAK_PASSWORD:              {status: http.StatusBadRequest, message: "Invalid password length"},
	pb.ErrorCode_ERROR_CODE_INVALID_USERNAME:           {status: http.StatusBadRequest, message: "Invalid username"},
	pb.ErrorCode_ERROR_CODE_PAYLOAD_TOO_LARGE:          {status: http.StatusRequestEntityTooLarge, message: "Request body too large"},
	pb.ErrorCode_ERROR_CODE_UNSUPPORTED_MEDIA_TYPE:     {status: http.StatusUnsupportedMediaType, message: "Unsupported content type"},
	pb.ErrorCode_ERROR_CODE_INVALID_CREDENTIALS:        {status: http.StatusUnauthorized, message: "Invalid credentials"},
	pb.ErrorCode_ERROR_CODE_USERNAME_CONFLICT:          {status: http.StatusConflict, message: "Username unavailable"},
	pb.ErrorCode_ERROR_CODE_REGISTRATION_DISABLED:      {status: http.StatusForbidden, message: "Registration disabled"},
	pb.ErrorCode_ERROR_CODE_SESSION_REQUIRED:           {status: http.StatusUnauthorized, message: "Session required"},
	pb.ErrorCode_ERROR_CODE_SESSION_INVALID:            {status: http.StatusUnauthorized, message: "Invalid session"},
	pb.ErrorCode_ERROR_CODE_SESSION_EXPIRED:            {status: http.StatusUnauthorized, message: "Session expired"},
	pb.ErrorCode_ERROR_CODE_ACCESS_TOKEN_REQUIRED:      {status: http.StatusUnauthorized, message: "Access token required"},
	pb.ErrorCode_ERROR_CODE_ACCESS_TOKEN_INVALID:       {status: http.StatusUnauthorized, message: "Invalid access token"},
	pb.ErrorCode_ERROR_CODE_ACCESS_TOKEN_EXPIRED:       {status: http.StatusUnauthorized, message: "Access token expired"},
	pb.ErrorCode_ERROR_CODE_REFRESH_TOKEN_REQUIRED:     {status: http.StatusUnauthorized, message: "Refresh token required"},
	pb.ErrorCode_ERROR_CODE_REFRESH_TOKEN_INVALID:      {status: http.StatusUnauthorized, message: "Invalid refresh token"},
	pb.ErrorCode_ERROR_CODE_REFRESH_TOKEN_EXPIRED:      {status: http.StatusUnauthorized, message: "Refresh token expired"},
	pb.ErrorCode_ERROR_CODE_REFRESH_TOKEN_REUSED:       {status: http.StatusUnauthorized, message: "Refresh token already used"},
	pb.ErrorCode_ERROR_CODE_SIGNATURE_INVALID:          {status: http.StatusUnauthorized, message: "Invalid request signature"},
	pb.ErrorCode_ERROR_CODE_TIMESTAMP_INVALID:          {status: http.StatusUnauthorized, message: "Invalid timestamp"},
	pb.ErrorCode_ERROR_CODE_NONCE_INVALID:              {status: http.StatusUnauthorized, message: "Invalid nonce"},
	pb.ErrorCode_ERROR_CODE_REQUEST_EXPIRED:            {status: http.StatusUnauthorized, message: "Request timestamp outside window"},
	pb.ErrorCode_ERROR_CODE_REPLAY_DETECTED:            {status: http.StatusConflict, message: "Request nonce already used"},
	pb.ErrorCode_ERROR_CODE_RATE_LIMITED:               {status: http.StatusTooManyRequests, message: "Too many requests"},
	pb.ErrorCode_ERROR_CODE_ORIGIN_REJECTED:            {status: http.StatusForbidden, message: "Origin rejected"},
	pb.ErrorCode_ERROR_CODE_CSRF_HEADER_REQUIRED:       {status: http.StatusForbidden, message: "Required request header missing or invalid"},
	pb.ErrorCode_ERROR_CODE_SECURITY_CHAIN_INVALID:     {status: http.StatusInternalServerError, message: "Security chain unavailable"},
	pb.ErrorCode_ERROR_CODE_SECURITY_STORE_UNAVAILABLE: {status: http.StatusServiceUnavailable, message: "Security store unavailable"},
	pb.ErrorCode_ERROR_CODE_SERVICE_UNAVAILABLE:        {status: http.StatusServiceUnavailable, message: "Service temporarily unavailable"},
	pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR:             {status: http.StatusInternalServerError, message: "Internal error"},
}

// NewMapper 固化注入的技术原因。已赋非零业务码始终按公开白名单验证，不从文案推断。
func NewMapper(causes Causes) func(error, int32) (int, int32, string) {
	rules := [...]rule{
		{cause: causes.InvalidRequest, code: pb.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		{cause: causes.InvalidTarget, code: pb.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		{cause: causes.BodyTooLarge, code: pb.ErrorCode_ERROR_CODE_PAYLOAD_TOO_LARGE},
		{cause: causes.ContentType, code: pb.ErrorCode_ERROR_CODE_UNSUPPORTED_MEDIA_TYPE},
		{cause: causes.SessionRequired, code: pb.ErrorCode_ERROR_CODE_SESSION_REQUIRED},
		{cause: causes.SessionInvalid, code: pb.ErrorCode_ERROR_CODE_SESSION_INVALID},
		{cause: causes.SessionExpired, code: pb.ErrorCode_ERROR_CODE_SESSION_EXPIRED},
		{cause: causes.AccessRequired, code: pb.ErrorCode_ERROR_CODE_ACCESS_TOKEN_REQUIRED},
		{cause: causes.AccessInvalid, code: pb.ErrorCode_ERROR_CODE_ACCESS_TOKEN_INVALID},
		{cause: causes.AccessExpired, code: pb.ErrorCode_ERROR_CODE_ACCESS_TOKEN_EXPIRED},
		{cause: causes.SignatureInvalid, code: pb.ErrorCode_ERROR_CODE_SIGNATURE_INVALID},
		{cause: causes.Timestamp, code: pb.ErrorCode_ERROR_CODE_TIMESTAMP_INVALID},
		{cause: causes.Nonce, code: pb.ErrorCode_ERROR_CODE_NONCE_INVALID},
		{cause: causes.RequestExpired, code: pb.ErrorCode_ERROR_CODE_REQUEST_EXPIRED},
		{cause: causes.Replay, code: pb.ErrorCode_ERROR_CODE_REPLAY_DETECTED},
		{cause: causes.RateLimited, code: pb.ErrorCode_ERROR_CODE_RATE_LIMITED},
		{cause: causes.Origin, code: pb.ErrorCode_ERROR_CODE_ORIGIN_REJECTED},
		{cause: causes.CSRFHeader, code: pb.ErrorCode_ERROR_CODE_CSRF_HEADER_REQUIRED},
		{cause: causes.Admission, code: pb.ErrorCode_ERROR_CODE_SECURITY_CHAIN_INVALID},
		{cause: causes.StoreUnavailable, code: pb.ErrorCode_ERROR_CODE_SECURITY_STORE_UNAVAILABLE},
		{cause: causes.RequestID, code: pb.ErrorCode_ERROR_CODE_SERVICE_UNAVAILABLE},
	}
	return func(err error, publicCode int32) (int, int32, string) {
		code := pb.ErrorCode(publicCode)
		if publicCode == 0 {
			for _, entry := range rules {
				if entry.cause != nil && errors.Is(err, entry.cause) {
					code = entry.code
					break
				}
			}
		}
		msg, exists := messages[code]
		if !exists {
			code = pb.ErrorCode_ERROR_CODE_INTERNAL_ERROR
			msg = messages[code]
		}
		return msg.status, int32(code), msg.message
	}
}

// Envelope 创建共享失败信封，仅接收映射后的稳定文案和服务端请求标识。
func Envelope(code int32, message, requestID string) proto.Message {
	return &pb.ErrorRsp{Code: code, Msg: message, RequestId: requestID}
}
