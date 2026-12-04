package handler_test

import (
	"testing"

	"github.com/gin-gonic/gin"

	"platform-admin/internal/framework/handler"
)

type request struct {
	ResourceID int64    `json:"-" form:"-" uri:"resource_id"`
	UserName   string   `json:"user_name" form:"user_name"`
	Enabled    bool     `json:"enabled" form:"enabled"`
	Weight     float64  `json:"weight" form:"weight"`
	Count      uint32   `json:"count" form:"count"`
	Tags       []string `json:"tags" form:"tags"`
}

type response struct {
	ErrorCode  int32  `json:"error_code"`
	ResultName string `json:"result_name"`
	Failure    any    `json:"failure,omitempty"`
}

func (r *response) SetErrorCode(code int32) { r.ErrorCode = code }

func newRouter() (*gin.Engine, *handler.Registrar) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	return engine, handler.NewRegistrar(engine)
}

func group(t *testing.T, registrar *handler.Registrar, prefix string, middleware ...gin.HandlerFunc) *handler.Registrar {
	t.Helper()
	g, err := registrar.Group(prefix, middleware...)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func noopHandler(*gin.Context, *request, *response) error { return nil }
