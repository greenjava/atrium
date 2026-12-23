// Package httpapi contains shared HTTP helpers and middleware.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ErrorBody is the machine-readable error payload returned by the API.
type ErrorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

// ErrorResponse is the top-level error envelope.
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}

// JSON writes v as JSON with the given status.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

// NoContent writes an empty 204 response.
func NoContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

// WriteError writes a structured API error.
func WriteError(w http.ResponseWriter, status int, code, message string, fields map[string]string) {
	JSON(w, status, ErrorResponse{Error: ErrorBody{Code: code, Message: message, Fields: fields}})
}

// BadRequest writes a 400 error.
func BadRequest(w http.ResponseWriter, code, message string, fields map[string]string) {
	WriteError(w, http.StatusBadRequest, code, message, fields)
}

// Unauthorized writes a 401 error.
func Unauthorized(w http.ResponseWriter, code, message string) {
	WriteError(w, http.StatusUnauthorized, code, message, nil)
}

// Forbidden writes a 403 error.
func Forbidden(w http.ResponseWriter, code, message string) {
	WriteError(w, http.StatusForbidden, code, message, nil)
}

// NotFound writes a 404 error.
func NotFound(w http.ResponseWriter, code, message string) {
	WriteError(w, http.StatusNotFound, code, message, nil)
}

// Conflict writes a 409 error.
func Conflict(w http.ResponseWriter, code, message string, fields map[string]string) {
	WriteError(w, http.StatusConflict, code, message, fields)
}

// Internal writes a 500 error without leaking implementation details.
func Internal(w http.ResponseWriter) {
	WriteError(w, http.StatusInternalServerError, "internal_error", "Internal server error", nil)
}

const maxRequestBody = 1 << 20 // 1 MiB

// DecodeJSON decodes a single JSON object from the request body.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("decode json: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("decode json: body must contain a single JSON object")
	}
	return nil
}

// IsTooLarge reports whether err is caused by the request body limit.
func IsTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}
