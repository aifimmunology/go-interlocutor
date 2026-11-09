package interlocutor

import (
	"errors"
	"fmt"
	"net/http"
)

// Kind classifies an Error. Each kind maps to exactly one HTTP status.
type Kind int

const (
	KindInternal Kind = iota
	KindBadRequest
	KindUnauthorized
	KindForbidden
	KindNotFound
	KindConflict
	KindPreconditionFailed
	KindPreconditionRequired
	KindValidation
	KindNotImplemented
)

var kindInfo = map[Kind]struct {
	status int
	code   string
}{
	KindInternal:             {http.StatusInternalServerError, "internal_error"},
	KindBadRequest:           {http.StatusBadRequest, "bad_request"},
	KindUnauthorized:         {http.StatusUnauthorized, "unauthorized"},
	KindForbidden:            {http.StatusForbidden, "forbidden"},
	KindNotFound:             {http.StatusNotFound, "not_found"},
	KindConflict:             {http.StatusConflict, "conflict"},
	KindPreconditionFailed:   {http.StatusPreconditionFailed, "precondition_failed"},
	KindPreconditionRequired: {http.StatusPreconditionRequired, "precondition_required"},
	KindValidation:           {http.StatusUnprocessableEntity, "validation_failed"},
	KindNotImplemented:       {http.StatusNotImplemented, "not_implemented"},
}

// Status is the HTTP status code for the kind.
func (k Kind) Status() int { return kindInfo[k].status }

// Code is the stable, machine-readable code sent in error responses.
func (k Kind) Code() string { return kindInfo[k].code }

// Error is the error type Stores and hooks return to control the HTTP
// response. Any other error type is reported as a 500 with a generic message
// (the detail is logged, never sent to the client).
type Error struct {
	Kind    Kind
	Message string
	Err     error // optional underlying cause; logged, not sent
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func newErr(k Kind, format string, args ...any) *Error {
	return &Error{Kind: k, Message: fmt.Sprintf(format, args...)}
}

// BadRequest: the request was malformed (400).
func BadRequest(format string, args ...any) error { return newErr(KindBadRequest, format, args...) }

// Unauthorized: authentication is missing or invalid (401).
func Unauthorized(format string, args ...any) error {
	return newErr(KindUnauthorized, format, args...)
}

// Forbidden: authenticated but not allowed (403).
func Forbidden(format string, args ...any) error { return newErr(KindForbidden, format, args...) }

// NotFound: the record does not exist (404).
func NotFound(format string, args ...any) error { return newErr(KindNotFound, format, args...) }

// Conflict: the write conflicts with existing state, e.g. a duplicate key (409).
func Conflict(format string, args ...any) error { return newErr(KindConflict, format, args...) }

// PreconditionFailed: an If-Match precondition did not hold (412).
func PreconditionFailed(format string, args ...any) error {
	return newErr(KindPreconditionFailed, format, args...)
}

// PreconditionRequired: a conditional header is mandatory (428).
func PreconditionRequired(format string, args ...any) error {
	return newErr(KindPreconditionRequired, format, args...)
}

// ValidationFailed: the body parsed but is semantically invalid (422).
func ValidationFailed(format string, args ...any) error {
	return newErr(KindValidation, format, args...)
}

// NotImplemented: the store does not support the requested operation (501).
func NotImplemented(format string, args ...any) error {
	return newErr(KindNotImplemented, format, args...)
}

// Wrap attaches a cause to a client-facing error.
func Wrap(err error, k Kind, format string, args ...any) error {
	return &Error{Kind: k, Message: fmt.Sprintf(format, args...), Err: err}
}

// KindOf returns the Kind of err (KindInternal for non-interlocutor errors).
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindInternal
}

// IsNotFound reports whether err is a NotFound error.
func IsNotFound(err error) bool { return err != nil && KindOf(err) == KindNotFound }
