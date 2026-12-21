package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// captureBody runs withBody and returns what the next handler saw.
func captureBody(t *testing.T, contentType, body string) (*requestBody, int, string) {
	t.Helper()
	var seen *requestBody
	h := withBody(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = bodyFrom(r)
		w.WriteHeader(http.StatusNoContent)
	}))
	headers := map[string]string{}
	if contentType != "" {
		headers["Content-Type"] = contentType
	}
	rec := send(h, "POST", "/x", body, headers)
	return seen, rec.Code, rec.Body.String()
}

func TestBodyJSONKeepsKeyOrderAndNumbers(t *testing.T) {
	body, code, _ := captureBody(t, "application/json; charset=utf-8",
		`{"zeta":1,"alpha":"a","frequency":60.0,"nested":{"k":[1,2]},"nothing":null,"zeta":2}`)
	if code != 204 {
		t.Fatalf("status = %d", code)
	}
	if strings.Join(body.keys, ",") != "zeta,alpha,frequency,nested,nothing" {
		t.Fatalf("keys = %v", body.keys)
	}
	if v, _ := body.get("zeta"); v != json.Number("2") {
		t.Fatalf("zeta = %#v, want last duplicate 2", v)
	}
	if v, ok := body.get("nothing"); !ok || v != nil {
		t.Fatalf("nothing = %#v, %v", v, ok)
	}
	if v, _ := body.get("nested"); v.(map[string]any)["k"].([]any)[1] != json.Number("2") {
		t.Fatalf("nested = %#v", v)
	}
}

func TestBodyFormURLEncoded(t *testing.T) {
	body, code, _ := captureBody(t, "application/x-www-form-urlencoded",
		"username=demo%40sentinel.dev&password=Pa+ss1&tag=a&tag=b&cfg[timeout]=5")
	if code != 204 {
		t.Fatalf("status = %d", code)
	}
	if strings.Join(body.keys, ",") != "username,password,tag,cfg" {
		t.Fatalf("keys = %v", body.keys)
	}
	if v, _ := body.get("username"); v != "demo@sentinel.dev" {
		t.Fatalf("username = %#v", v)
	}
	if v, _ := body.get("password"); v != "Pa ss1" {
		t.Fatalf("password = %#v", v)
	}
	if v, _ := body.get("tag"); len(v.([]any)) != 2 {
		t.Fatalf("tag = %#v", v)
	}
	if v, _ := body.get("cfg"); v.(map[string]any)["timeout"] != "5" {
		t.Fatalf("cfg = %#v", v)
	}
}

func TestBodyEmptyOrOtherContentTypeIsEmptyObject(t *testing.T) {
	for _, tc := range []struct{ contentType, body string }{
		{"application/json", ""}, {"", ""}, {"text/plain", "hello"}, {"application/json", "  \n"},
	} {
		body, code, _ := captureBody(t, tc.contentType, tc.body)
		if code != 204 || body == nil || len(body.keys) != 0 || body.array {
			t.Fatalf("%+v: code %d body %+v", tc, code, body)
		}
	}
}

func TestBodyMalformedJSONIs400(t *testing.T) {
	for _, raw := range []string{`{"a":`, `{"a":1}x`, `"text"`, `42`, `null`, `{a:1}`} {
		_, code, out := captureBody(t, "application/json", raw)
		if code != 400 || !strings.Contains(out, `"statusCode":400`) || !strings.Contains(out, `"error":"Bad Request"`) {
			t.Fatalf("%q: status %d body %s", raw, code, out)
		}
	}
}

func TestBodyJSONArrayIsFlagged(t *testing.T) {
	body, code, _ := captureBody(t, "application/json", `[{"a":1}]`)
	if code != 204 || !body.array {
		t.Fatalf("code %d body %+v", code, body)
	}
}

func TestBodyTooLargeIs413(t *testing.T) {
	big := `{"a":"` + strings.Repeat("x", maxBodyBytes) + `"}`
	_, code, out := captureBody(t, "application/json", big)
	if code != 413 || !strings.Contains(out, `"error":"Payload Too Large"`) {
		t.Fatalf("status %d body %s", code, out)
	}
}

func TestBodyFromWithoutMiddlewareIsEmpty(t *testing.T) {
	req, _ := http.NewRequest("GET", "/", nil)
	if b := bodyFrom(req); b == nil || len(b.keys) != 0 {
		t.Fatalf("bodyFrom = %+v", b)
	}
}
