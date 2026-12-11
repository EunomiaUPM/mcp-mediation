package core

import (
	"context"
	"errors"
	"fmt"
)

// Error codes returned to the LLM (docs/02-herramientas.md, "Errores normalizados").
const (
	CodeInvalidArgument       = "invalid_argument"
	CodeToolDisabled          = "tool_disabled"
	CodeRateLimited           = "rate_limited"
	CodeConnectorUnavailable  = "connector_unavailable"
	CodeConnectorUnauthorized = "connector_unauthorized"
	CodeProviderUnknown       = "provider_unknown"
	CodeProviderNotOnboarded  = "provider_not_onboarded"
	CodeNotFound              = "not_found"
	CodePolicyRejected        = "policy_rejected"
	CodeNeedsDecision         = "needs_decision"
	CodeTransferNotReady      = "transfer_not_ready"
	CodeTransferSuspended     = "transfer_suspended"
	CodeUpstream              = "upstream_error"
	CodeTimeout               = "timeout"
)

// Error is the typed error every layer returns; the MCP adapter turns it into an isError result.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	Hint      string `json:"hint,omitempty"`
	// Details carries progress made before the failure (agreement_id, steps...) so the client can resume.
	Details map[string]any `json:"details,omitempty"`
	Status  int            `json:"-"`
	Cause   error          `json:"-"`
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

func Errf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...), Retryable: retryable(code)}
}

func (e *Error) WithHint(h string) *Error { e.Hint = h; return e }

func retryable(code string) bool {
	switch code {
	case CodeRateLimited, CodeConnectorUnavailable, CodeTransferNotReady, CodeTransferSuspended, CodeTimeout:
		return true
	}
	return false
}

// AsError normalises any error into an *Error.
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Code: CodeTimeout, Message: "operation timed out", Retryable: true, Cause: err}
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Code: CodeTimeout, Message: "operation cancelled", Retryable: true, Cause: err}
	}
	return &Error{Code: CodeUpstream, Message: err.Error(), Cause: err}
}

// IsCode reports whether err carries the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
