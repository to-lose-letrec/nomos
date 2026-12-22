package lift

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// BackendRefusedError is a model backend's refusal of a request: an HTTP
// client error. It carries the backend's own message without the surrounding
// response body.
type BackendRefusedError struct {
	Backend string // "anthropic", "fireworks"
	Status  int
	Message string
}

func (e *BackendRefusedError) Error() string {
	hint := ""
	switch e.Status {
	case http.StatusNotFound:
		hint = " (is the model name right? choose one with --model)"
	case http.StatusUnauthorized, http.StatusForbidden:
		hint = " (is the API key set and valid?)"
	case http.StatusPaymentRequired, http.StatusPreconditionFailed:
		hint = " (check the account's billing and limits)"
	}
	return fmt.Sprintf("%s refused the request, HTTP %d: %s%s", e.Backend, e.Status, e.Message, hint)
}

// Permanent reports whether the same refusal will meet every further request
// in this run: the key is not accepted, the model does not exist, or the
// account is suspended or out of credit. A
// refusal of one particular request (a 400 or 422, say) is not permanent.
func (e *BackendRefusedError) Permanent() bool {
	switch e.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound,
		http.StatusPaymentRequired, http.StatusPreconditionFailed:
		// 402 and 412 are how backends report an account that is out of
		// credit or suspended.
		return true
	}
	return false
}

// IsPermanentBackendError reports whether err is a refusal that every other
// request in the run will also meet, so that the run should stop and say so
// once instead of failing paragraph by paragraph.
func IsPermanentBackendError(err error) bool {
	var refused *BackendRefusedError
	return errors.As(err, &refused) && refused.Permanent()
}

// PermanentBackendError returns the refusal inside err, without the context
// the failing call wrapped around it, when IsPermanentBackendError(err). The
// refusal is about the run, not about the step that happened to meet it
// first.
func PermanentBackendError(err error) (error, bool) {
	var refused *BackendRefusedError
	if errors.As(err, &refused) && refused.Permanent() {
		return refused, true
	}
	return nil, false
}

// newBackendRefused builds the error for an HTTP client-error response,
// pulling the message out of the JSON error envelope both backends use.
func newBackendRefused(backend string, status int, body []byte) *BackendRefusedError {
	return &BackendRefusedError{Backend: backend, Status: status, Message: refusalMessage(body)}
}

func refusalMessage(body []byte) string {
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		var obj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(envelope.Error, &obj) == nil && obj.Message != "" {
			return obj.Message
		}
		var s string
		if json.Unmarshal(envelope.Error, &s) == nil && s != "" {
			return s
		}
		if envelope.Message != "" {
			return envelope.Message
		}
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		return "no message"
	}
	return truncate(msg, 200)
}
