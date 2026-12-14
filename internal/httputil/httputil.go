// Package httputil provides shared JSON request decoding and response/error writers for Covey's HTTP handlers.
package httputil

import (
	"encoding/json"
	"io"
	"net/http"
)

// ErrorBody is the standard JSON error payload returned by Covey's HTTP endpoints.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteJSON encodes v as JSON with the given HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError writes a standard JSON error response with code and message fields.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, ErrorBody{Code: code, Message: message})
}

// DecodeJSON reads at most maxBytes from r.Body and decodes JSON into dst.
func DecodeJSON(r *http.Request, maxBytes int64, dst any) error {
	return json.NewDecoder(io.LimitReader(r.Body, maxBytes)).Decode(dst)
}
