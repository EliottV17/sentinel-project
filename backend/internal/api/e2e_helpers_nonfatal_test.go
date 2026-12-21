//go:build e2e

package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// tryDo is do without a *testing.T: it returns errors instead of failing the test, so
// it is safe to call from goroutines other than the test's (t.Fatal must only run on
// the test goroutine). The body and options are those of do.
func (a *testAPI) tryDo(method, path string, body any, opts ...requestOptions) (testResponse, error) {
	var reader io.Reader
	contentType := ""
	switch b := body.(type) {
	case nil:
	case string:
		reader, contentType = strings.NewReader(b), "application/json"
	case url.Values:
		reader, contentType = strings.NewReader(b.Encode()), "application/x-www-form-urlencoded"
	default:
		data, err := json.Marshal(b)
		if err != nil {
			return testResponse{}, fmt.Errorf("marshal body: %w", err)
		}
		reader, contentType = bytes.NewReader(data), "application/json"
	}
	req, err := http.NewRequest(method, a.http.URL+path, reader)
	if err != nil {
		return testResponse{}, fmt.Errorf("new request: %w", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, opt := range opts {
		if opt.Token != "" {
			req.Header.Set("Authorization", "Bearer "+opt.Token)
		}
		for k, v := range opt.Headers {
			req.Header.Set(k, v)
		}
	}
	resp, err := a.http.Client().Do(req)
	if err != nil {
		return testResponse{}, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return testResponse{}, fmt.Errorf("read body: %w", err)
	}
	return testResponse{status: resp.StatusCode, header: resp.Header, body: data}, nil
}
