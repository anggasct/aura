package fault

import (
	"errors"
	"slices"
)

type Code interface{ ~string }

type codedError interface {
	CodeString() string
}

type Error[C Code] struct {
	Code   C
	Detail string
	cause  error
}

func New[C Code](code C, detail string) error {
	return &Error[C]{Code: code, Detail: detail}
}

func Wrap[C Code](code C, detail string, cause error) error {
	return &Error[C]{Code: code, Detail: detail, cause: cause}
}

func (e *Error[C]) Error() string {
	if e == nil {
		return "<nil>"
	}
	text := string(e.Code)
	if e.Detail != "" {
		text += ": " + e.Detail
	}
	if e.cause != nil {
		text += ": " + e.cause.Error()
	}
	return text
}

func (e *Error[C]) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *Error[C]) CodeString() string {
	if e == nil {
		return ""
	}
	return string(e.Code)
}

func CodeString(err error) (string, bool) {
	var target codedError
	if errors.As(err, &target) && target != nil {
		if code := target.CodeString(); code != "" {
			return code, true
		}
	}
	return "", false
}

func InnerCodeString(err error, skip ...string) (string, bool) {
	if err == nil {
		return "", false
	}
	var walk func(error) (string, bool)
	walk = func(cur error) (string, bool) {
		if cur == nil {
			return "", false
		}
		if c, ok := any(cur).(codedError); ok {
			if code := c.CodeString(); code != "" && !slices.Contains(skip, code) {
				return code, true
			}
		}
		if next := errors.Unwrap(cur); next != nil {
			return walk(next)
		}
		if multi, ok := any(cur).(interface{ Unwrap() []error }); ok {
			for _, sub := range multi.Unwrap() {
				if code, ok := walk(sub); ok {
					return code, true
				}
			}
		}
		return "", false
	}
	return walk(err)
}

func CodeOf[C Code](err error) (C, bool) {
	var target *Error[C]
	if errors.As(err, &target) && target != nil {
		return target.Code, true
	}
	var zero C
	return zero, false
}

func HasCode[C Code](err error, code C) bool {
	c, ok := CodeOf[C](err)
	return ok && c == code
}
