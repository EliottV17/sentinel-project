package api

import (
	"encoding/json"
	"reflect"
	"regexp"
	"testing"
)

func bodyOf(t *testing.T, raw string) *requestBody {
	t.Helper()
	body, err := parseJSONBody([]byte(raw))
	if err != nil {
		t.Fatalf("parseJSONBody(%s): %v", raw, err)
	}
	return body
}

func assertMessages(t *testing.T, v *validation, want []string) {
	t.Helper()
	if len(want) == 0 {
		if v.failed() {
			t.Fatalf("messages = %q, want none", v.messages)
		}
		return
	}
	if !reflect.DeepEqual(v.messages, want) {
		t.Fatalf("messages = %q\nwant       %q", v.messages, want)
	}
}

func TestValidationUnknownPropertiesFirstInBodyOrder(t *testing.T) {
	v := validate(bodyOf(t, `{"is_public":true,"name":"","extra":1}`), "name")
	v.required("name", isString(), notEmpty())
	assertMessages(t, v, []string{
		"property is_public should not exist", "property extra should not exist", "name should not be empty",
	})
}

func TestValidationMissingRequiredFieldListsEveryRuleInClassValidatorOrder(t *testing.T) {
	// Rules are given in decorator order; class-validator reports them bottom-up.
	v := validate(bodyOf(t, `{}`), "name", "target")
	v.required("name", isString(), notEmpty(), minLength(1), maxLength(100))
	v.required("target", isString(), notEmpty(), check(func(any) bool { return false }, "target is bad"))
	assertMessages(t, v, []string{
		"name must be shorter than or equal to 100 characters",
		"name must be longer than or equal to 1 characters",
		"name should not be empty",
		"name must be a string",
		"target is bad",
		"target should not be empty",
		"target must be a string",
	})
}

func TestValidationNullRequiredAndOptionalSkips(t *testing.T) {
	v := validate(bodyOf(t, `{"username":null,"phonenumber":null}`), "username", "phonenumber", "frequency")
	v.required("username", isString(), notEmpty())
	v.optional("phonenumber", isString())
	v.optional("frequency", isInt())
	assertMessages(t, v, []string{"username should not be empty", "username must be a string"})
}

func TestValidationMessages(t *testing.T) {
	alnum := regexp.MustCompile(`^[a-zA-Z0-9]+$`)
	cases := []struct {
		name  string
		body  string
		field string
		rules []rule
		want  []string
	}{
		{"string", `{"f":5}`, "f", []rule{isString()}, []string{"f must be a string"}},
		{"not empty", `{"f":""}`, "f", []rule{notEmpty()}, []string{"f should not be empty"}},
		{"not empty number ok", `{"f":0}`, "f", []rule{notEmpty()}, nil},
		{"min length", `{"f":"ab"}`, "f", []rule{minLength(3)}, []string{"f must be longer than or equal to 3 characters"}},
		{"max length", `{"f":"abcd"}`, "f", []rule{maxLength(3)}, []string{"f must be shorter than or equal to 3 characters"}},
		{"length counts code points", `{"f":"ñé😀"}`, "f", []rule{maxLength(3), minLength(3)}, nil},
		{"email ok", `{"email":"a.b+c@example.co"}`, "email", []rule{isEmail()}, nil},
		{"email bad", `{"email":"nope"}`, "email", []rule{isEmail()}, []string{"email must be an email"}},
		{"email no tld", `{"email":"a@localhost"}`, "email", []rule{isEmail()}, []string{"email must be an email"}},
		{"email number", `{"email":5}`, "email", []rule{isEmail()}, []string{"email must be an email"}},
		{"int ok", `{"f":60}`, "f", []rule{isInt()}, nil},
		{"int float zero fraction ok", `{"f":60.0}`, "f", []rule{isInt()}, nil},
		{"int fraction", `{"f":60.5}`, "f", []rule{isInt()}, []string{"f must be an integer number"}},
		{"int string", `{"f":"60"}`, "f", []rule{isInt()}, []string{"f must be an integer number"}},
		{"int max int32 ok", `{"f":2147483647}`, "f", []rule{isInt()}, nil},
		{"int min int32 ok", `{"f":-2147483648}`, "f", []rule{isInt()}, nil},
		{"int above int32", `{"f":2147483648}`, "f", []rule{isInt()}, []string{"f must be an integer number"}},
		{"int below int32", `{"f":-2147483649}`, "f", []rule{isInt()}, []string{"f must be an integer number"}},
		{"int 1e20", `{"f":1e20}`, "f", []rule{isInt()}, []string{"f must be an integer number"}},
		{"object ok", `{"f":{"a":1}}`, "f", []rule{isObject()}, nil},
		{"object array", `{"f":[1]}`, "f", []rule{isObject()}, []string{"f must be an object"}},
		{"object string", `{"f":"x"}`, "f", []rule{isObject()}, []string{"f must be an object"}},
		{"matches custom", `{"username":"a-b"}`, "username", []rule{matches(alnum, "Username must be alphanumeric")}, []string{"Username must be alphanumeric"}},
		{"matches non string", `{"username":1}`, "username", []rule{matches(alnum, "Username must be alphanumeric")}, []string{"Username must be alphanumeric"}},
		{"min custom", `{"frequency":5}`, "frequency", []rule{minValue(10, "frequency must be greater than or equal to 10")}, []string{"frequency must be greater than or equal to 10"}},
		{"min default", `{"f":5}`, "f", []rule{minValue(10, "")}, []string{"f must not be less than 10"}},
		{"min ok", `{"f":10}`, "f", []rule{minValue(10, "")}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := validate(bodyOf(t, tc.body), tc.field)
			v.required(tc.field, tc.rules...)
			assertMessages(t, v, tc.want)
		})
	}
}

func TestValidationArrayBody(t *testing.T) {
	v := validate(bodyOf(t, `[1]`), "name")
	v.required("name", isString())
	assertMessages(t, v, []string{"an unknown value was passed to the validate function"})
}

func TestValidationValueAccessors(t *testing.T) {
	body := bodyOf(t, `{"frequency":120,"name":"x"}`)
	if n, ok := intValue(body, "frequency"); !ok || n != 120 {
		t.Fatalf("intValue = %d, %v", n, ok)
	}
	for raw, want := range map[string]int64{
		`{"f":2147483647}`: 2147483647, `{"f":-2147483648}`: -2147483648, `{"f":1e2}`: 100,
	} {
		if n, ok := intValue(bodyOf(t, raw), "f"); !ok || n != want {
			t.Fatalf("intValue(%s) = %d, %v; want %d", raw, n, ok, want)
		}
	}
	for _, raw := range []string{`{"f":2147483648}`, `{"f":-2147483649}`, `{"f":1e20}`, `{"f":-1e20}`, `{"f":1.5}`} {
		if n, ok := intValue(bodyOf(t, raw), "f"); ok {
			t.Fatalf("intValue(%s) = %d, ok; want rejected", raw, n)
		}
	}
	if s, ok := stringValue(body, "name"); !ok || s != "x" {
		t.Fatalf("stringValue = %q, %v", s, ok)
	}
	if _, ok := stringValue(body, "missing"); ok {
		t.Fatal("stringValue(missing) ok")
	}
	if v, _ := body.get("frequency"); v != json.Number("120") {
		t.Fatalf("raw = %#v", v)
	}
}
