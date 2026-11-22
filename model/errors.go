package model

import (
	"fmt"
	"net/http"
)

// APIError the provider answered with an HTTP error status.
// Callers read the message without knowing the SDK. 429 and 5xx also match ErrUnavailable.
type APIError struct {
	Status   int
	Message  string
	Endpoint string
	// The SDK's own error.
	Err error
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("provider error %d %s", e.Status, http.StatusText(e.Status))
	if e.Endpoint != "" {
		s += "(" + e.Endpoint + ")"
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

func (e *APIError) Unwrap() error { return e.Err }

func (e *APIError) Is(target error) bool {
	return target == ErrUnavailable && (e.Status == http.StatusTooManyRequests || e.Status >= http.StatusInternalServerError)
}
