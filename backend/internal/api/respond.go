package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// Nest's HttpException "error" names; only 413 differs from net/http's status text.
var errorNames = map[int]string{
	http.StatusRequestEntityTooLarge: "Payload Too Large",
}

func errorName(status int) string {
	if name, ok := errorNames[status]; ok {
		return name
	}
	return http.StatusText(status)
}

// nestError is the NestJS default error body.
type nestError struct {
	StatusCode int    `json:"statusCode"`
	Message    any    `json:"message"`
	Error      string `json:"error,omitempty"`
}

// jsonMarshal encodes like JSON.stringify: no HTML escaping, no trailing newline.
func jsonMarshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// writeJSON writes v as a JSON response with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := jsonMarshal(v)
	if err != nil {
		slog.Error("encode response", "error", err)
		status = http.StatusInternalServerError
		data, _ = jsonMarshal(nestError{StatusCode: status, Message: "Internal server error"})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// writeError writes {"statusCode","message","error"} with a string message.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, nestError{StatusCode: status, Message: message, Error: errorName(status)})
}

// writeValidationErrors writes the ValidationPipe 400 with an array of messages.
func writeValidationErrors(w http.ResponseWriter, messages []string) {
	writeJSON(w, http.StatusBadRequest, nestError{
		StatusCode: http.StatusBadRequest, Message: messages, Error: errorName(http.StatusBadRequest),
	})
}

// writeInternalError logs err and writes Nest's generic 500 body (no "error" key).
func writeInternalError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	writeJSON(w, http.StatusInternalServerError,
		nestError{StatusCode: http.StatusInternalServerError, Message: "Internal server error"})
}

// writeNotImplemented is the placeholder response of handlers owned by later tasks.
func writeNotImplemented(w http.ResponseWriter) {
	writeError(w, http.StatusNotImplemented, "Not implemented")
}

// writeNotFound is Nest's 404 for an unknown route or method: "Cannot <METHOD> <url>".
func writeNotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "Cannot "+r.Method+" "+r.URL.RequestURI())
}

// Timestamp marshals as a UTC ISO-8601 string with milliseconds, like Date.toJSON.
type Timestamp time.Time

const timestampLayout = "2006-01-02T15:04:05.000Z"

// MarshalJSON implements json.Marshaler.
func (t Timestamp) MarshalJSON() ([]byte, error) {
	return []byte(`"` + time.Time(t).UTC().Format(timestampLayout) + `"`), nil
}

// timestampPtr converts a nullable time; nil marshals as null.
func timestampPtr(t *time.Time) *Timestamp {
	if t == nil {
		return nil
	}
	ts := Timestamp(*t)
	return &ts
}
