package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// maxBodyBytes matches the 100kb default limit of Express's json/urlencoded parsers.
const maxBodyBytes = 100 * 1024

// requestBody is a decoded JSON or form body: a generic map that remembers key order
// (class-validator reports unknown properties in body order). JSON numbers stay
// json.Number so integer checks see the exact literal.
type requestBody struct {
	keys   []string
	values map[string]any
	array  bool // the JSON body was an array (ValidationPipe rejects it)
}

func emptyBody() *requestBody { return &requestBody{values: map[string]any{}} }

// get returns a property and whether it was present (a JSON null is present with nil).
func (b *requestBody) get(key string) (any, bool) {
	v, ok := b.values[key]
	return v, ok
}

func (b *requestBody) set(key string, value any) {
	if _, ok := b.values[key]; !ok {
		b.keys = append(b.keys, key)
	}
	b.values[key] = value
}

type bodyKey struct{}

// bodyFrom returns the body decoded by withBody; never nil.
func bodyFrom(r *http.Request) *requestBody {
	if b, ok := r.Context().Value(bodyKey{}).(*requestBody); ok {
		return b
	}
	return emptyBody()
}

// withBody decodes JSON and form bodies for every request before routing, like the
// Express body parsers: malformed JSON → 400, more than 100kb → 413, any other
// content type or an empty body → empty object.
func withBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if r.Body == nil || (mediaType != "application/json" && mediaType != "application/x-www-form-urlencoded") {
			next.ServeHTTP(w, r)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(w, http.StatusRequestEntityTooLarge, "request entity too large")
				return
			}
			writeError(w, http.StatusBadRequest, "request aborted")
			return
		}
		var body *requestBody
		if mediaType == "application/json" {
			body, err = parseJSONBody(data)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		} else {
			body = parseFormBody(string(data))
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), bodyKey{}, body)))
	})
}

// parseJSONBody accepts an object or an array (Express strict mode); whitespace only is {}.
func parseJSONBody(data []byte) (*requestBody, error) {
	body := emptyBody()
	if len(bytes.TrimSpace(data)) == 0 {
		return body, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, malformedJSON(err)
	}
	switch tok {
	case json.Delim('['):
		var rest []any
		if err := json.Unmarshal(data, &rest); err != nil {
			return nil, malformedJSON(err)
		}
		body.array = true
		return body, nil
	case json.Delim('{'):
	default:
		return nil, malformedJSON(fmt.Errorf("unexpected %v at the start of the body", tok))
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, malformedJSON(err)
		}
		key, _ := keyTok.(string)
		var value any
		if err := dec.Decode(&value); err != nil {
			return nil, malformedJSON(err)
		}
		body.set(key, value)
	}
	if _, err := dec.Token(); err != nil { // closing brace
		return nil, malformedJSON(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, malformedJSON(errors.New("unexpected data after the JSON object"))
	}
	return body, nil
}

func malformedJSON(err error) error {
	return fmt.Errorf("Unexpected token in JSON: %v", err) //nolint:staticcheck // Nest-style message
}

// parseFormBody decodes application/x-www-form-urlencoded like qs (extended: true) for
// the shapes a form can carry: repeated keys become arrays, a[b]=c becomes nested
// objects and a[]=c appends to an array.
func parseFormBody(raw string) *requestBody {
	body := emptyBody()
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		rawKey, rawValue, _ := strings.Cut(pair, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			key = rawKey
		}
		value, err := url.QueryUnescape(rawValue)
		if err != nil {
			value = rawValue
		}
		if key == "" {
			continue
		}
		root, path := splitFormKey(key)
		existing, _ := body.get(root)
		body.set(root, assignFormValue(existing, path, value))
	}
	return body
}

// splitFormKey turns "a[b][]" into ("a", ["b", ""]).
func splitFormKey(key string) (string, []string) {
	open := strings.IndexByte(key, '[')
	if open <= 0 || !strings.HasSuffix(key, "]") {
		return key, nil
	}
	root, rest := key[:open], key[open:]
	var path []string
	for len(rest) > 0 {
		if rest[0] != '[' {
			return key, nil
		}
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			return key, nil
		}
		path = append(path, rest[1:end])
		rest = rest[end+1:]
	}
	return root, path
}

func assignFormValue(existing any, path []string, value string) any {
	if len(path) == 0 {
		switch current := existing.(type) {
		case nil:
			return value
		case []any:
			return append(current, value)
		default:
			return []any{current, value}
		}
	}
	if path[0] == "" {
		list, _ := existing.([]any)
		return append(list, assignFormValue(nil, path[1:], value))
	}
	object, ok := existing.(map[string]any)
	if !ok {
		object = map[string]any{}
	}
	object[path[0]] = assignFormValue(object[path[0]], path[1:], value)
	return object
}
