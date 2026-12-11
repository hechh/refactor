package handler

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/emptypb"
)

var testRspDescriptor = makeTestRspDescriptor()

type testRsp struct {
	code int32
	msg  string
}

func (r *testRsp) ProtoReflect() protoreflect.Message {
	m := dynamicpb.NewMessage(testRspDescriptor)
	m.Set(testRspDescriptor.Fields().ByNumber(1), protoreflect.ValueOfInt32(r.code))
	m.Set(testRspDescriptor.Fields().ByNumber(2), protoreflect.ValueOfString(r.msg))
	return m
}

func (r *testRsp) SetErrorRsp(code int32, msg string) { r.code, r.msg = code, msg }

// Build a genuine descriptor without coupling framework tests to the project's generated package.
func makeTestRspDescriptor() protoreflect.MessageDescriptor {
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name: proto.String("handler_fixture.proto"), Syntax: proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("FixtureRsp"), Field: []*descriptorpb.FieldDescriptorProto{
			{Name: proto.String("code"), Number: proto.Int32(1), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
			{Name: proto.String("msg"), Number: proto.Int32(2), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
		}}},
	}, nil)
	if err != nil {
		panic(err)
	}
	return file.Messages().Get(0)
}

func TestRegistrar(t *testing.T) {
	t.Run("[BR-01/AC-01] validates handler and preserves chain order", func(t *testing.T) {
		var order []string
		stage := func(label string) gin.HandlerFunc {
			return func(c *gin.Context) { order = append(order, label); c.Next() }
		}
		engine := gin.New()
		registrar := NewRegistrar(engine, Config{Public: []gin.HandlerFunc{stage("public")}})
		group := registrar.Public("/a", stage("module A"))
		if err := Get(group, "/list", func(c *gin.Context, _ *emptypb.Empty, _ *testRsp) error {
			order = append(order, "handler A")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := registrar.Raw(registrar.Public("/b", stage("module B")), http.MethodGet, "/list",
			func(c *gin.Context) { c.Status(http.StatusNoContent) }); err != nil {
			t.Fatal(err)
		}
		if err := registrar.Seal(); err != nil {
			t.Fatal(err)
		}
		if err := registrar.Raw(group, http.MethodGet, "/late", stage("late")); err == nil {
			t.Fatal("accepted late route")
		}
		if err := registrar.Seal(); err == nil || !strings.Contains(err.Error(), "GET /a/late") {
			t.Fatalf("晚注册错误未阻断启动或缺少定位：%v", err)
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/a/list", nil))
		if out.Code != http.StatusOK || !reflect.DeepEqual(order, []string{"public", "module A", "handler A"}) {
			t.Fatalf("status %d, order %v", out.Code, order)
		}
	})

	for _, tc := range []struct {
		name     string
		register func(*Registrar, *gin.Engine) error
	}{
		{"duplicate route", func(r *Registrar, _ *gin.Engine) error {
			g := r.Public("/a")
			if err := r.Raw(g, http.MethodGet, "/same", noop); err != nil {
				return err
			}
			return r.Raw(g, http.MethodGet, "/same", noop)
		}},
		{"untracked route on engine", func(r *Registrar, e *gin.Engine) error { e.GET("/other", noop); return r.Seal() }},
		{"non-Public raw route", func(r *Registrar, _ *gin.Engine) error {
			return r.Raw(r.Protected("/a"), http.MethodGet, "/raw", noop)
		}},
		{"invalid response", func(r *Registrar, _ *gin.Engine) error {
			return Get(r.Public("/a"), "/bad", func(*gin.Context, *emptypb.Empty, *emptypb.Empty) error { return nil })
		}},
	} {
		t.Run("[BR-01/AC-18] "+tc.name, func(t *testing.T) {
			engine := gin.New()
			registrar := NewRegistrar(engine, Config{})
			if err := tc.register(registrar, engine); err == nil {
				t.Fatal("invalid declaration accepted")
			}
			if err := registrar.Seal(); err == nil {
				t.Fatal("invalid router was sealed")
			}
		})
	}
}

func TestRegistrar_Protected_MissingDependencyLocation(t *testing.T) {
	registrar := NewRegistrar(gin.New(), Config{})
	err := Get(registrar.Protected("/a"), "/private", func(*gin.Context, *emptypb.Empty, *testRsp) error {
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "GET /a/private") || !strings.Contains(err.Error(), "Protected") {
		t.Fatalf("受保护路由的装配错误缺少方法、路径或档位：%v", err)
	}
	if err := registrar.Seal(); err == nil {
		t.Fatal("无安全阶段的注册不能封存")
	}
}

func noop(*gin.Context) {}
