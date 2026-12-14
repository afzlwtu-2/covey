// Tests for shared JSON HTTP response and decoding helpers in package httputil.
package httputil

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteJSONAndError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusCreated, map[string]string{"ok": "yes"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["ok"] != "yes" {
		t.Fatalf("unexpected body: %q (%v)", rec.Body.String(), err)
	}

	errRec := httptest.NewRecorder()
	WriteError(errRec, http.StatusBadRequest, "bad_request", "missing field")
	if errRec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", errRec.Code)
	}
	var eb ErrorBody
	if err := json.Unmarshal(errRec.Body.Bytes(), &eb); err != nil {
		t.Fatalf("unmarshal error body: %v", err)
	}
	if eb.Code != "bad_request" || eb.Message != "missing field" {
		t.Fatalf("got %+v", eb)
	}
}

func TestDecodeJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"covey"}`))
	var dst struct {
		Name string `json:"name"`
	}
	if err := DecodeJSON(req, 1024, &dst); err != nil {
		t.Fatalf("DecodeJSON: %v", err)
	}
	if dst.Name != "covey" {
		t.Fatalf("Name = %q, want covey", dst.Name)
	}
}
