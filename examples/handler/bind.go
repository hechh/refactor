package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

// GET 查询参数使用 form 标签，路径参数使用 uri 标签。
func bindGET[R any](c *gin.Context) (*R, int) {
	req := new(R)
	params := make(map[string][]string, len(c.Params))
	for _, param := range c.Params {
		params[param.Key] = []string{param.Value}
	}
	// 先映射路径值，再由 ShouldBindQuery 对完整请求统一校验，避免 required 字段尚未赋值。
	// 仅来自路径的字段应标记 form:"-"，防止查询参数覆盖。
	if err := binding.MapFormWithTag(req, params, "uri"); err != nil {
		return nil, http.StatusBadRequest
	}
	if err := c.ShouldBindQuery(req); err != nil {
		return nil, http.StatusBadRequest
	}
	return req, 0
}

func bindPOST[R any](c *gin.Context) (*R, int) {
	contentTypes := c.Request.Header.Values("Content-Type")
	if len(contentTypes) != 1 {
		return nil, http.StatusUnsupportedMediaType
	}
	media, _, err := mime.ParseMediaType(contentTypes[0])
	if err != nil || media != "application/json" {
		return nil, http.StatusUnsupportedMediaType
	}
	if c.Request.Body == nil {
		return nil, http.StatusBadRequest
	}
	decoder := json.NewDecoder(c.Request.Body)
	var body json.RawMessage
	if err := decoder.Decode(&body); err != nil {
		return nil, jsonErrorStatus(err)
	}
	// 先检查原始 JSON 的顶层类型，避免泛型请求类型接受数组或标量。
	if bytes.TrimSpace(body)[0] != '{' {
		return nil, http.StatusBadRequest
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, jsonErrorStatus(err)
	}
	requestDecoder := json.NewDecoder(bytes.NewReader(body))
	requestDecoder.DisallowUnknownFields()
	var req *R
	if err := requestDecoder.Decode(&req); err != nil {
		return nil, jsonErrorStatus(err)
	}
	if req == nil || !bindPath(c, req) {
		return nil, http.StatusBadRequest
	}
	return req, 0
}

func jsonErrorStatus(err error) int {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func bindPath(c *gin.Context, target any) bool {
	if len(c.Params) == 0 {
		// 无路径参数时也须校验 JSON 字段，校验规则统一交给 Gin。
		return binding.Validator == nil || binding.Validator.ValidateStruct(target) == nil
	}
	return c.ShouldBindUri(target) == nil
}
