package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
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
}

type atomicHandler struct {
	box    *atomic.Pointer[handlerBox]
	attrs  []slog.Attr
	groups []string
}

func (h *atomicHandler) current() slog.Handler {
	base := h.box.Load().handler
	for _, g := range h.groups {
		base = base.WithGroup(g)
	}
	if len(h.attrs) > 0 {
		base = base.WithAttrs(h.attrs)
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
	merged := make([]slog.Attr, len(h.attrs)+len(attrs))
	copy(merged, h.attrs)
	copy(merged[len(h.attrs):], attrs)
	return &atomicHandler{box: h.box, attrs: merged, groups: h.groups}
}

func (h *atomicHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	merged := make([]string, len(h.groups)+1)
	copy(merged, h.groups)
	merged[len(h.groups)] = name
	return &atomicHandler{box: h.box, attrs: h.attrs, groups: merged}
}

type Controller struct {
	levelVar *slog.LevelVar
	writer   io.Writer
	box      atomic.Pointer[handlerBox]
	format   atomic.Value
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
	c := &Controller{
		levelVar: lv,
		writer:   w,
	}
	c.box.Store(&handlerBox{handler: buildHandler(name, w, lv)})
	c.format.Store(name)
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
	if v, ok := c.format.Load().(string); ok {
		return v
	}
	return "text"
}

func (c *Controller) Update(level, format string) error {
	if c == nil {
		return nil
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
		c.box.Store(&handlerBox{handler: buildHandler(name, c.writer, c.levelVar)})
		c.format.Store(name)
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
