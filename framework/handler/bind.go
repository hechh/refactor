package handler

import (
	"bytes"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	_BODY_KEY       = "platform-admin/handler/body"
	_REQUEST_KEY    = "platform-admin/handler/request"
	_DEFAULT_BODY   = 1 << 20
	_MAX_BODY_LIMIT = 10 << 20
)

// BodyBytes caches the raw wire representation for both binding and signature verification.
func BodyBytes(c *gin.Context, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = _DEFAULT_BODY
	}
	maxBytes = min(maxBytes, _MAX_BODY_LIMIT)
	if stored, ok := c.Get(_BODY_KEY); ok {
		body := stored.([]byte)
		if int64(len(body)) > maxBytes {
			return nil, ErrBodyTooLarge
		}
		return body, nil
	}
	if c.Request.ContentLength > maxBytes {
		return nil, ErrBodyTooLarge
	}
	if c.Request.Body == nil || c.Request.Body == http.NoBody {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBytes+1))
	if err != nil {
		return nil, ErrInvalidRequest
	}
	if int64(len(body)) > maxBytes {
		return nil, ErrBodyTooLarge
	}
	c.Set(_BODY_KEY, body)
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

// bindEnvelope validates the wire input into a request-private object before authentication uses the raw bytes.
func bindEnvelope(c *gin.Context, req proto.Message, maxBytes int64) error {
	method := c.Request.Method
	if method != http.MethodPost && method != http.MethodPut && method != http.MethodPatch {
		return nil
	}
	values := c.Request.Header.Values("Content-Type")
	if len(values) != 1 || values[0] != "application/json" {
		return ErrContentType
	}
	body, err := BodyBytes(c, maxBytes)
	if err != nil {
		return err
	}
	if len(body) == 0 {
		body = []byte("{}")
	}
	if len(bytes.TrimSpace(body)) == 0 || bytes.TrimSpace(body)[0] != '{' {
		return ErrInvalidRequest
	}
	if err := protojson.Unmarshal(body, req); err != nil {
		return ErrInvalidRequest
	}
	return nil
}
