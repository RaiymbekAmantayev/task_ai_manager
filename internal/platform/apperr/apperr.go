// Package apperr defines application errors that map to HTTP responses and Telegram messages.
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

type Error struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	cause   error
}

func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.cause)
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.cause }

func (e *Error) With(k string, v any) *Error {
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	e.Details[k] = v
	return e
}

func New(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

func Validation(msg string) *Error { return New(http.StatusBadRequest, "validation_failed", msg) }
func Unauthenticated(msg string) *Error {
	return New(http.StatusUnauthorized, "unauthenticated", msg)
}
func Forbidden(msg string) *Error { return New(http.StatusForbidden, "forbidden", msg) }
func NotFound(what string) *Error {
	return New(http.StatusNotFound, "not_found", what+" not found")
}
func Conflict(code, msg string) *Error { return New(http.StatusConflict, code, msg) }
func Rule(code, msg string) *Error     { return New(http.StatusUnprocessableEntity, code, msg) }
func RateLimited(msg string) *Error    { return New(http.StatusTooManyRequests, "rate_limited", msg) }
func Unavailable(code, msg string) *Error {
	return New(http.StatusServiceUnavailable, code, msg)
}
func Internal(cause error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: "internal_error", Message: "internal error", cause: cause}
}

// As extracts an *Error; unknown errors become internal errors.
func As(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return Internal(err)
}

func Is(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
