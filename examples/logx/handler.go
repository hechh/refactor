package logx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type asyncHandler struct {
	deliver  func(context.Context, slog.Level, []byte) error
	format   string
	options  slog.HandlerOptions
	bindings []handlerBinding
}

type handlerBinding struct {
	attrs []slog.Attr
	group string
}

func (h *asyncHandler) Enabled(_ context.Context, level slog.Level) bool {
	return acceptsLevel(h.options.Level, level)
}

func acceptsLevel(current slog.Leveler, level slog.Level) bool {
	return current == nil || level >= current.Level()
}

func (h *asyncHandler) Handle(ctx context.Context, record slog.Record) error {
	buffer := recordBufferPool.Get().(*bytes.Buffer)
	buffer.Reset()
	defer func() {
		buffer.Reset()
		recordBufferPool.Put(buffer)
	}()
	var handler slog.Handler
	if h.format == "json" {
		handler = slog.NewJSONHandler(buffer, &h.options)
	} else {
		handler = &textHandler{writer: buffer, options: h.options}
	}
	for _, binding := range h.bindings {
		if binding.group != "" {
			handler = handler.WithGroup(binding.group)
		} else {
			handler = handler.WithAttrs(binding.attrs)
		}
	}
	if err := handler.Handle(ctx, record); err != nil {
		return err
	}
	return h.deliver(ctx, record.Level, buffer.Bytes())
}

type textHandler struct {
	writer  io.Writer
	options slog.HandlerOptions
	attrs   []slog.Attr
	groups  []string
}

func (h *textHandler) Enabled(_ context.Context, level slog.Level) bool {
	return acceptsLevel(h.options.Level, level)
}

func (h *textHandler) Handle(_ context.Context, record slog.Record) error {
	when := record.Time
	if when.IsZero() {
		when = time.Now()
	}
	if _, err := fmt.Fprintf(h.writer, "[%s][%-5s] %s", when.Local().Format("2006-01-02 15:04:05"), textLevel(record.Level), record.Message); err != nil {
		return err
	}
	if h.options.AddSource && record.PC != 0 {
		frame, _ := runtime.CallersFrames([]uintptr{record.PC}).Next()
		if frame.File != "" {
			_, _ = fmt.Fprintf(h.writer, " source=%s:%d", frame.File, frame.Line)
		}
	}
	writeAttr := func(attr slog.Attr) bool { writeTextAttr(h.writer, h.groups, attr); return true }
	for _, attr := range h.attrs {
		writeTextAttr(h.writer, nil, attr)
	}
	record.Attrs(writeAttr)
	_, err := io.WriteString(h.writer, "\n")
	return err
}

func writeTextAttr(writer io.Writer, groups []string, attr slog.Attr) {
	attr.Value = attr.Value.Resolve()
	if attr.Key == "" {
		return
	}
	if attr.Value.Kind() == slog.KindGroup {
		nextGroups := append(append([]string(nil), groups...), attr.Key)
		for _, child := range attr.Value.Group() {
			writeTextAttr(writer, nextGroups, child)
		}
		return
	}
	parts := append(append([]string(nil), groups...), attr.Key)
	_, _ = fmt.Fprintf(writer, " %s=%s", strings.Join(parts, "."), textValue(attr.Value))
}

func textLevel(level slog.Level) string {
	if level == LevelFatal {
		return "FATAL"
	}
	switch level {
	case slog.LevelDebug:
		return "DEBUG"
	case slog.LevelInfo:
		return "INFO"
	case slog.LevelWarn:
		return "WARN"
	case slog.LevelError:
		return "ERROR"
	default:
		return strings.ToUpper(level.String())
	}
}

func (h *textHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := *h
	clone.attrs = append([]slog.Attr(nil), h.attrs...)
	for _, attr := range attrs {
		for i := len(h.groups) - 1; i >= 0; i-- {
			attr = slog.Attr{Key: h.groups[i], Value: slog.GroupValue(attr)}
		}
		clone.attrs = append(clone.attrs, attr)
	}
	return &clone
}

func (h *textHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	clone := *h
	clone.groups = append(append([]string(nil), h.groups...), name)
	return &clone
}

func textValue(value slog.Value) string {
	switch value.Kind() {
	case slog.KindString:
		return strconv.Quote(value.String())
	case slog.KindBool:
		return strconv.FormatBool(value.Bool())
	case slog.KindInt64:
		return strconv.FormatInt(value.Int64(), 10)
	case slog.KindUint64:
		return strconv.FormatUint(value.Uint64(), 10)
	case slog.KindFloat64:
		return strconv.FormatFloat(value.Float64(), 'g', -1, 64)
	case slog.KindDuration:
		return strconv.Quote(value.Duration().String())
	case slog.KindTime:
		return strconv.Quote(value.Time().Format(time.RFC3339Nano))
	default:
		return strconv.Quote(fmt.Sprint(value.Any()))
	}
}

func (h *asyncHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clone := *h
	clone.bindings = append(append([]handlerBinding(nil), h.bindings...), handlerBinding{attrs: append([]slog.Attr(nil), attrs...)})
	return &clone
}

func (h *asyncHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	clone := *h
	clone.bindings = append(append([]handlerBinding(nil), h.bindings...), handlerBinding{group: name})
	return &clone
}
