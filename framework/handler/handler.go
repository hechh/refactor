package handler

import (
	"errors"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Handler receives one request and one fresh response value per invocation.
type Handler[R any, T any] func(*gin.Context, *R, *T) error

// IRsp sets the wire envelope without coupling the framework to generated types.
type IRsp interface {
	SetErrorRsp(code int32, msg string)
}

// validateTypes checks the wire descriptor as well as the generated method set.
func validateTypes[R any, T any]() error {
	if _, ok := any(new(R)).(proto.Message); !ok {
		return errors.New("request must be a protobuf value type")
	}
	response, ok := any(new(T)).(proto.Message)
	if !ok {
		return errors.New("response must be a protobuf value type")
	}
	if _, ok := any(new(T)).(IRsp); !ok {
		return errors.New("response does not implement IRsp")
	}
	fields := response.ProtoReflect().Descriptor().Fields()
	if !validEnvelopeField(fields.ByNumber(1), "code", protoreflect.Int32Kind) ||
		!validEnvelopeField(fields.ByNumber(2), "msg", protoreflect.StringKind) {
		return errors.New("response requires int32 code = 1 and string msg = 2")
	}
	return nil
}

func validEnvelopeField(field protoreflect.FieldDescriptor, name protoreflect.Name, kind protoreflect.Kind) bool {
	return field != nil && field.Name() == name && field.Kind() == kind &&
		field.Cardinality() == protoreflect.Optional && !field.HasPresence()
}
