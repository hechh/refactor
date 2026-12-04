package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"
)

// IRsp 定义带错误码的 Protobuf 响应，普通 JSON 响应只需实现 SetErrorCode。
type IRsp interface {
	proto.Message
	GetErrorCode() int32
	SetErrorCode(int32)
}

// Wrap 将强类型处理函数适配为 Gin 处理函数，仅支持 GET 和 POST 请求。
// 请求通过 form、uri 和 json 标签绑定，响应指针须实现 SetErrorCode。
func Wrap[R, T any, Out responsePointer[T]](handler Handler[R, T]) gin.HandlerFunc {
	return func(c *gin.Context) {
		if handler == nil {
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		var req *R
		var status int
		switch c.Request.Method {
		case http.MethodGet:
			req, status = bindGET[R](c)
		case http.MethodPost:
			req, status = bindPOST[R](c)
		default:
			c.Header("Allow", "GET, POST")
			status = http.StatusMethodNotAllowed
		}
		if status != 0 {
			c.AbortWithStatus(status)
			return
		}
		rsp := new(T)
		writeOutcome[T, Out](c, rsp, handler(c, req, rsp))
	}
}
