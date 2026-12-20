package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
)

func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("invalid log level %q (valid: debug, info, warn, error)", s)
	}
}

func ParseFormat(s string) (string, error) {
	switch strings.ToLower(s) {
	case "text", "json":
		return strings.ToLower(s), nil
	default:
		return "", fmt.Errorf("invalid log format %q (valid: text, json)", s)
	}
}

type handlerBox struct {
	handler slog.Handler
	format  string
}

type handlerOp struct {
	group string
	attrs []slog.Attr
}

type atomicHandler struct {
	box *atomic.Pointer[handlerBox]
	ops []handlerOp
}

func (h *atomicHandler) current() slog.Handler {
	base := h.box.Load().handler
	for _, op := range h.ops {
		if op.group != "" {
			base = base.WithGroup(op.group)
		} else if len(op.attrs) > 0 {
			base = base.WithAttrs(op.attrs)
		}
	}
	return base
}

func (h *atomicHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.current().Enabled(ctx, level)
}

//nolint:gocritic // slog.Handler requires slog.Record by value.
func (h *atomicHandler) Handle(ctx context.Context, record slog.Record) error {
	return h.current().Handle(ctx, record)
}

func (h *atomicHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	merged := make([]handlerOp, len(h.ops)+1)
	copy(merged, h.ops)
	copied := make([]slog.Attr, len(attrs))
	copy(copied, attrs)
	merged[len(h.ops)] = handlerOp{attrs: copied}
	return &atomicHandler{box: h.box, ops: merged}
}

func (h *atomicHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	merged := make([]handlerOp, len(h.ops)+1)
	copy(merged, h.ops)
	merged[len(h.ops)] = handlerOp{group: name}
	return &atomicHandler{box: h.box, ops: merged}
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

type Controller struct {
	levelVar *slog.LevelVar
	writer   io.Writer
	box      atomic.Pointer[handlerBox]
	logger   *slog.Logger
}

func NewController(level, format string, w io.Writer) (*Controller, error) {
	lvl, err := ParseLevel(level)
	if err != nil {
		return nil, err
	}
	name, err := ParseFormat(format)
	if err != nil {
		return nil, err
	}
	lv := &slog.LevelVar{}
	lv.Set(lvl)
	sw := &syncWriter{w: w}
	c := &Controller{
		levelVar: lv,
		writer:   sw,
	}
	c.box.Store(&handlerBox{handler: buildHandler(name, sw, lv), format: name})
	c.logger = slog.New(&atomicHandler{box: &c.box})
	return c, nil
}

func buildHandler(format string, w io.Writer, leveler slog.Leveler) slog.Handler {
	opts := &slog.HandlerOptions{Level: leveler}
	if format == "json" {
		return slog.NewJSONHandler(w, opts)
	}
	return slog.NewTextHandler(w, opts)
}

func (c *Controller) Logger() *slog.Logger {
	if c == nil {
		return slog.Default()
	}
	return c.logger
}

func (c *Controller) Level() slog.Level {
	if c == nil {
		return slog.LevelInfo
	}
	return c.levelVar.Level()
}

func (c *Controller) Format() string {
	if c == nil {
		return "text"
	}
	if b := c.box.Load(); b != nil && b.format != "" {
		return b.format
	}
	return "text"
}

func (c *Controller) Update(level, format string) error {
	if c == nil {
		return errors.New("logging controller must not be nil")
	}
	lvl, err := ParseLevel(level)
	if err != nil {
		return err
	}
	name, err := ParseFormat(format)
	if err != nil {
		return err
	}
	c.levelVar.Set(lvl)
	if name != c.Format() {
		c.box.Store(&handlerBox{handler: buildHandler(name, c.writer, c.levelVar), format: name})
	}
	return nil
}

func New(level, format string, w io.Writer) (*slog.Logger, error) {
	c, err := NewController(level, format, w)
	if err != nil {
		return nil, err
	}
	return c.Logger(), nil
}

func Setup(level, format string, w io.Writer) (*slog.Logger, error) {
	l, err := New(level, format, w)
	if err != nil {
		return nil, err
	}
	slog.SetDefault(l)
	return l, nil
}
