package fk2

import (
	"errors"
	"fmt"
)

// Code is an FK/2 error code (spec 14, TCK PROTOCOL section 2).
type Code string

// Error codes.
const (
	CodeUnsupported        Code = "unsupported"
	CodeBadRequest         Code = "bad_request"
	CodeUnknownRef         Code = "unknown_ref"
	CodeInvalidInput       Code = "invalid_input"
	CodeConflict           Code = "conflict"
	CodeBackendUnavailable Code = "backend_unavailable"
	CodeNotInteger         Code = "not_integer"
	CodeOverflow           Code = "overflow"
	CodeInternal           Code = "internal"
)

// Error is the error type of the package. Match by code with errors.Is
// against the sentinels below, or read Code via CodeOf.
type Error struct {
	Code    Code
	Message string
	Err     error // underlying cause, if any
}

// Sentinels for errors.Is. They match any *Error with the same Code.
var (
	ErrBadRequest         = &Error{Code: CodeBadRequest}
	ErrInvalidInput       = &Error{Code: CodeInvalidInput}
	ErrConflict           = &Error{Code: CodeConflict}
	ErrBackendUnavailable = &Error{Code: CodeBackendUnavailable}
	ErrNotInteger         = &Error{Code: CodeNotInteger}
	ErrOverflow           = &Error{Code: CodeOverflow}
)

func (e *Error) Error() string {
	msg := string(e.Code)
	if e.Message != "" {
		msg += ": " + e.Message
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return "fk2: " + msg
}

// Unwrap returns the underlying cause.
func (e *Error) Unwrap() error { return e.Err }

// Is matches on Code so that errors.Is(err, ErrConflict) works.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// CodeOf returns the Code of err, or CodeInternal for foreign errors.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeInternal
}

func newErr(code Code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// backendErr maps an error from a handler to the package's error type: errors
// that already are *Error pass through, anything else (a dead connection, a
// timeout) means the backend is unreachable (spec 14.1).
func backendErr(err error) error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return err
	}
	return &Error{Code: CodeBackendUnavailable, Err: err}
}
