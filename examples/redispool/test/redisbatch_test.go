package redispool_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/hechh/framework/pkg/redispool"
)

type batchTestClient struct {
	redispool.IClient
	writes [][]any
	reads  []any
	err    error
}

func (*batchTestClient) UniqueId() uint32                { return 1 }
func (c *batchTestClient) MGet(...string) ([]any, error) { return c.reads, c.err }
func (c *batchTestClient) MSet(args ...any) error {
	c.writes = append(c.writes, args)
	return c.err
}

type batchTestMessage struct {
	redispool.Message
	value    string
	buffer   []byte
	err      error
	decodes  int
	nilInput bool
}

func (m *batchTestMessage) MarshalVT() ([]byte, error) {
	if m.buffer != nil {
		copy(m.buffer, m.value)
		return m.buffer, m.err
	}
	return []byte(m.value), m.err
}

func (m *batchTestMessage) UnmarshalVT(data []byte) error {
	m.decodes++
	m.nilInput = data == nil
	m.value = string(data)
	return m.err
}

func TestBatchSaveOwnsPayloadAndKeepsDirtyFlags(t *testing.T) {
	client := &batchTestClient{}
	buffer := make([]byte, 2)
	first := redispool.NewValue(client, &batchTestMessage{value: "ab", buffer: buffer}, redispool.STRING, "first")
	clean := redispool.NewValue(client, &batchTestMessage{value: "cd", buffer: buffer}, redispool.STRING, "second")
	first.Change()
	if err := redispool.SaveDirectly(first, clean); err != nil {
		t.Fatal(err)
	}
	if err := redispool.Save(first, clean); err != nil {
		t.Fatal(err)
	}
	want := [][]any{{"first", "ab", "second", "cd"}, {"first", "ab"}}
	if !reflect.DeepEqual(client.writes, want) {
		t.Fatalf("writes = %v, want %v", client.writes, want)
	}
	if !first.IsChanged() || clean.IsChanged() {
		t.Fatal("saving changed the dirty flags")
	}
}

func TestBatchMarshalErrorPreventsAllWrites(t *testing.T) {
	cause := errors.New("marshal failed")
	first, second := &batchTestClient{}, &batchTestClient{}
	values := []*redispool.Value{
		redispool.NewValue(first, &batchTestMessage{value: "ok"}, redispool.STRING, "first"),
		redispool.NewValue(second, &batchTestMessage{err: cause}, redispool.STRING, "second"),
	}
	if err := redispool.SaveDirectly(values...); !errors.Is(err, cause) || len(first.writes)+len(second.writes) != 0 {
		t.Fatalf("error = %v, writes = %v and %v", err, first.writes, second.writes)
	}
}

func TestBatchRejectsWrongReplyLengthBeforeDecoding(t *testing.T) {
	for _, reply := range [][]any{nil, {"one", "extra"}} {
		client := &batchTestClient{reads: reply}
		message := &batchTestMessage{value: "untouched"}
		if err := redispool.Load(redispool.NewValue(client, message, redispool.STRING, "key")); err == nil || message.decodes != 0 || message.value != "untouched" {
			t.Fatalf("reply %v: error = %v, decoded %d times", reply, err, message.decodes)
		}
	}
}

func TestBatchLoadDecodesMissingAndBinaryReplies(t *testing.T) {
	client := &batchTestClient{reads: []any{nil, []byte{0, 255}, ""}}
	missing, binary, empty := &batchTestMessage{}, &batchTestMessage{}, &batchTestMessage{}
	if err := redispool.Load(redispool.NewValue(client, missing, redispool.STRING, "missing"), redispool.NewValue(client, binary, redispool.STRING, "binary"), redispool.NewValue(client, empty, redispool.STRING, "empty")); err != nil {
		t.Fatal(err)
	}
	if missing.decodes != 1 || !missing.nilInput || binary.value != "\x00\xff" || !empty.nilInput {
		t.Fatalf("unexpected decode: %+v, %+v, %+v", missing, binary, empty)
	}
}
