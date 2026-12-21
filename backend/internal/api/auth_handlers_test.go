package api

import (
	"testing"
)

// Unit tests for the auth handlers' paths that end before any database access.

func TestLoginValidation(t *testing.T) {
	jsonHeaders := map[string]string{"Content-Type": "application/json"}
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"empty body", `{}`, []string{
			"username should not be empty", "username must be a string",
			"password should not be empty", "password must be a string",
		}},
		{"empty strings", `{"username":"","password":""}`, []string{
			"username should not be empty", "password should not be empty",
		}},
		{"non-string values", `{"username":42,"password":true}`, []string{
			"username must be a string", "password must be a string",
		}},
		{"null values", `{"username":null,"password":null}`, []string{
			"username should not be empty", "username must be a string",
			"password should not be empty", "password must be a string",
		}},
		{"unknown property first", `{"email":"a@b.co","username":"u","password":"p"}`, []string{
			"property email should not exist",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := unitServer(t, nil)
			rec := send(s.Handler(), "POST", "/api/v1/auth/login", tc.body, jsonHeaders)
			assertError(t, rec, 400, tc.want, "Bad Request")
		})
	}
}

func TestLoginFormValidation(t *testing.T) {
	s := unitServer(t, nil)
	rec := send(s.Handler(), "POST", "/api/v1/auth/login", "username=&password=x",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	assertError(t, rec, 400, []string{"username should not be empty"}, "Bad Request")
}

func TestDemoLoginWithoutConfiguredEmail(t *testing.T) {
	s := unitServer(t, map[string]string{"DEMO_USER_EMAIL": ""})
	rec := send(s.Handler(), "POST", "/api/v1/auth/demo-login", `{"email":"someone@example.com"}`,
		map[string]string{"Content-Type": "application/json"})
	assertError(t, rec, 503, "Demo account is not configured", "Service Unavailable")
}
