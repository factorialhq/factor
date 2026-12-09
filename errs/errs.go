// Package errs is panic-based error handling for HTTP handlers: assert a condition anywhere in a request, and the
// Recoverer turns the panic into a response. ValidationError becomes 400 with its message, PermissionError 403,
// anything else 500 with a generic message and the stack logged.
package errs

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
)

// AssertInternal panics with msg when cond is false. Inside a request the Recoverer logs it with a stack trace and
// answers 500 without the message: only for invariants that should never break.
func AssertInternal(cond bool, msg string) {
	if !cond {
		panic(errors.New(msg))
	}
}

// AssertErrInternal logs err and panics with msg when err isn't nil, as AssertInternal.
func AssertErrInternal(err error, msg string) {
	if err != nil {
		log.Println(err)
	}
	AssertInternal(err == nil, msg)
}

// AssertErrInternalNoMsg logs err and panics with its own message when it isn't nil, as AssertInternal.
func AssertErrInternalNoMsg(err error) {
	if err != nil {
		log.Println(err)
		AssertInternal(err == nil, err.Error())
	}
}

// Check reports whether err isn't nil, printing it with a stack trace. A cancelled context only gets a short line.
func Check(err error) bool {
	if err == nil {
		return false
	}
	// A client that navigated away is not a fault, and a stack trace for one
	// reads like a crash. Everything else still gets the full trace.
	if errors.Is(err, context.Canceled) {
		log.Printf("request cancelled before it finished: %v", err)
		return true
	}
	debug.PrintStack()
	fmt.Printf("\n\n\n%v\n\n\n", err)
	return true
}

// AssertExternal panics with a ValidationError carrying msg when cond is false. Inside a request the Recoverer
// answers 400 with msg, which the user sees.
func AssertExternal(cond bool, msg string) {
	if !cond {
		panic(NewValidationError(msg))
	}
}

// AssertErrExternal logs err and panics with a ValidationError carrying msg when err isn't nil.
func AssertErrExternal(err error, msg string) {
	if err != nil {
		log.Println(err)
	}
	AssertExternal(err == nil, msg)
}

// AssertErrExternalNoMsg logs err and panics with a ValidationError carrying its message when it isn't nil.
func AssertErrExternalNoMsg(err error) {
	if err != nil {
		log.Println(err)
		AssertExternal(err == nil, err.Error())
	}
}

// CollectNonNilErr appends err to errs unless it's nil.
func CollectNonNilErr(errs []error, err error) []error {
	if err == nil {
		return errs
	}
	return append(errs, err)
}

// ValidationError is a bad request: its message is meant for the user.
type ValidationError struct {
	Message string
	// cause is the error behind the message, say the database's constraint violation, for errors.As
	cause error
}

func (e *ValidationError) Error() string {
	return e.Message
}

func (e *ValidationError) Unwrap() error {
	return e.cause
}

func NewValidationError(msg string) error {
	return &ValidationError{Message: msg}
}

// NewValidationErrorFrom is a validation error with msg that keeps cause reachable through errors.As
func NewValidationErrorFrom(msg string, cause error) error {
	return &ValidationError{Message: msg, cause: cause}
}

// PermissionError is a request the actor isn't allowed to make, as opposed to a malformed one.
type PermissionError struct {
	Message string
}

func (e *PermissionError) Error() string {
	return e.Message
}

func NewPermissionError(msg string) error {
	return &PermissionError{Message: msg}
}

// AsError turns a recovered panic value into an error.
func AsError(v any) error {
	switch e := v.(type) {
	case error:
		return e
	case string:
		return errors.New(e)
	default:
		return fmt.Errorf("%v", e)
	}
}
