package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWriteErrorNestFormat(t *testing.T) {
	cases := []struct {
		status    int
		errorText string
	}{
		{400, "Bad Request"}, {401, "Unauthorized"}, {403, "Forbidden"}, {404, "Not Found"},
		{413, "Payload Too Large"}, {501, "Not Implemented"}, {503, "Service Unavailable"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		writeError(rec, tc.status, "boom")
		assertError(t, rec, tc.status, "boom", tc.errorText)
	}
}

func TestWriteValidationErrorsUsesArray(t *testing.T) {
	rec := httptest.NewRecorder()
	writeValidationErrors(rec, []string{"name should not be empty", "name must be a string"})
	assertError(t, rec, 400, []any{"name should not be empty", "name must be a string"}, "Bad Request")
}

func TestWriteInternalErrorHidesDetails(t *testing.T) {
	rec := httptest.NewRecorder()
	writeInternalError(rec, httptest.NewRequest("GET", "/x", nil), errors.New("secret detail"))
	assertError(t, rec, 500, "Internal server error", "")
}

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusCreated, map[string]any{"a": 1})
	if rec.Code != 201 || rec.Body.String() != `{"a":1}` || rec.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("got %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
	}
}

func TestTimestampJSON(t *testing.T) {
	loc := time.FixedZone("X", -5*3600)
	value := time.Date(2026, 10, 1, 7, 0, 0, 123456789, loc)
	type row struct {
		At    Timestamp  `json:"at"`
		Maybe *Timestamp `json:"maybe"`
		Set   *Timestamp `json:"set"`
	}
	data, err := jsonMarshal(row{At: Timestamp(value), Maybe: timestampPtr(nil), Set: timestampPtr(&value)})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"at":"2026-10-01T12:00:00.123Z","maybe":null,"set":"2026-10-01T12:00:00.123Z"}`
	if string(data) != want {
		t.Fatalf("json = %s, want %s", data, want)
	}
	whole := Timestamp(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC))
	if data, _ := jsonMarshal(whole); string(data) != `"2026-10-01T12:00:00.000Z"` {
		t.Fatalf("json = %s", data)
	}
}
