// 这组测试覆盖 error_code.proto 与 envelope.proto，保证跨进程的失败字段及框架错误段一致。
package packet

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Test_Protocol_ErrorCode 验证 ErrorCode 枚举的契约：仅含 0 成功、-1 未知失败与 1~10000 框架段内部错误，覆盖 BR-22、AC-59。
func Test_Protocol_ErrorCode(t *testing.T) {
	cases := []struct {
		name      string
		enum      protoreflect.Name
		minNumber protoreflect.EnumNumber
		maxNumber protoreflect.EnumNumber
	}{
		{
			name: "[BR-22/AC-59] 成功零值", enum: "OK", minNumber: 0, maxNumber: 0,
		},
		{
			name: "[BR-22/AC-59] 未知失败使用唯一允许的负值", enum: "UNKNOWN", minNumber: -1, maxNumber: -1,
		},
		{
			name: "[BR-22/AC-59] 可分类内部失败限定在框架段", enum: "INTERNAL", minNumber: 1, maxNumber: 10000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			desc, err := protoregistry.GlobalFiles.FindDescriptorByName("packet.ErrorCode")
			enum, ok := desc.(protoreflect.EnumDescriptor)
			if err != nil || !ok {
				t.Fatalf("packet.ErrorCode: got %T, %v; want enum", desc, err)
			}
			if got := enum.Values().Len(); got != len(cases) {
				t.Errorf("packet.ErrorCode: got %d values; want %d", got, len(cases))
			}
			value := enum.Values().ByName(tc.enum)
			if value == nil || value.Number() < tc.minNumber || value.Number() > tc.maxNumber {
				t.Errorf("%s: got %v; want range [%d,%d]", tc.enum, value, tc.minNumber, tc.maxNumber)
			}
		})
	}
}

// Test_Protocol_ErrorEnvelope 验证框架失败信封的字段契约：code、msg 与 trace_id 的编号、标量类型及数量，覆盖 BR-22、AC-59。
func Test_Protocol_ErrorEnvelope(t *testing.T) {
	cases := []struct {
		name   string
		field  protoreflect.Name
		number protoreflect.FieldNumber
		kind   protoreflect.Kind
	}{
		{
			name:   "[BR-22/AC-59] 失败码使用整型协议字段",
			field:  "code",
			number: 1,
			kind:   protoreflect.Int32Kind,
		},
		{
			name:   "[BR-22/AC-59] 失败消息使用可公开的文本字段",
			field:  "msg",
			number: 2,
			kind:   protoreflect.StringKind,
		},
		{
			name:   "[BR-22/AC-59] 关联标识属于框架信封",
			field:  "trace_id",
			number: 3,
			kind:   protoreflect.StringKind,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			desc, err := protoregistry.GlobalFiles.FindDescriptorByName("packet.ErrorEnvelope")
			message, ok := desc.(protoreflect.MessageDescriptor)
			if err != nil || !ok {
				t.Fatalf("packet.ErrorEnvelope: got %T, %v; want message", desc, err)
			}
			if got := message.Fields().Len(); got != len(cases) {
				t.Errorf("packet.ErrorEnvelope: got %d fields; want %d", got, len(cases))
			}
			field := message.Fields().ByName(tc.field)
			if field == nil || field.Number() != tc.number || field.Kind() != tc.kind || field.IsList() {
				t.Errorf("%s: got %v; want scalar %s number %d", tc.field, field, tc.kind, tc.number)
			}
		})
	}
}
