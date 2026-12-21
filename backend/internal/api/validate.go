package api

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// validation reproduces Nest's ValidationPipe (whitelist + forbidNonWhitelisted) with
// class-validator default messages:
//
//	v := validate(bodyFrom(r), "name", "target")      // allowed properties
//	v.required("name", isString(), notEmpty())         // rules in decorator order
//	v.optional("frequency", isInt(), minValue(10, "frequency must be greater than or equal to 10"))
//	if v.failed() { writeValidationErrors(w, v.messages); return }
//
// Unknown properties come first, in body order; then fields in call order (DTO
// declaration order); within a field every failing rule is listed bottom-up, the order
// class-validator reports decorators in.
type validation struct {
	body     *requestBody
	messages []string
}

// rule is one class-validator constraint: ok reports whether a value passes, message
// renders the error for a field.
type rule struct {
	ok      func(value any) bool
	message func(field string) string
}

func validate(body *requestBody, allowed ...string) *validation {
	v := &validation{body: body}
	if body.array {
		v.messages = append(v.messages, "an unknown value was passed to the validate function")
		return v
	}
	known := make(map[string]bool, len(allowed))
	for _, field := range allowed {
		known[field] = true
	}
	for _, key := range body.keys {
		if !known[key] {
			v.messages = append(v.messages, "property "+key+" should not exist")
		}
	}
	return v
}

// required applies every rule even when the field is absent or null.
func (v *validation) required(field string, rules ...rule) {
	if v.body.array {
		return
	}
	value, _ := v.body.get(field)
	v.apply(field, value, rules)
}

// optional skips the rules when the field is absent or null (@IsOptional).
func (v *validation) optional(field string, rules ...rule) {
	if v.body.array {
		return
	}
	value, present := v.body.get(field)
	if !present || value == nil {
		return
	}
	v.apply(field, value, rules)
}

func (v *validation) apply(field string, value any, rules []rule) {
	for i := len(rules) - 1; i >= 0; i-- {
		if !rules[i].ok(value) {
			v.messages = append(v.messages, rules[i].message(field))
		}
	}
}

func (v *validation) failed() bool { return len(v.messages) > 0 }

func fixed(message string) func(string) string { return func(string) string { return message } }

func isString() rule {
	return rule{
		ok:      func(value any) bool { _, ok := value.(string); return ok },
		message: func(f string) string { return f + " must be a string" },
	}
}

func notEmpty() rule {
	return rule{
		ok:      func(value any) bool { return value != nil && value != "" },
		message: func(f string) string { return f + " should not be empty" },
	}
}

func minLength(n int) rule {
	return rule{
		ok: func(value any) bool {
			s, ok := value.(string)
			return ok && stringLength(s) >= n
		},
		message: func(f string) string {
			return f + " must be longer than or equal to " + strconv.Itoa(n) + " characters"
		},
	}
}

func maxLength(n int) rule {
	return rule{
		ok: func(value any) bool {
			s, ok := value.(string)
			return ok && stringLength(s) <= n
		},
		message: func(f string) string {
			return f + " must be shorter than or equal to " + strconv.Itoa(n) + " characters"
		},
	}
}

// stringLength counts like validator.js isLength: code points minus variation selectors.
func stringLength(s string) int {
	return utf8.RuneCountInString(s) - strings.Count(s, "\uFE0E") - strings.Count(s, "\uFE0F")
}

func isEmail() rule {
	return rule{
		ok: func(value any) bool {
			s, ok := value.(string)
			return ok && validEmail(s)
		},
		message: func(f string) string { return f + " must be an email" },
	}
}

// isInt is @IsInt narrowed to the int32 range of the database INTEGER columns: an
// integer-valued number outside [-2147483648, 2147483647] (e.g. 1e20) fails with the same
// "must be an integer number" message instead of overflowing later (deliberate deviation:
// class-validator accepts it and Prisma then failed with a 500).
func isInt() rule {
	return rule{
		ok: func(value any) bool {
			_, ok := int32Of(value)
			return ok
		},
		message: func(f string) string { return f + " must be an integer number" },
	}
}

func isObject() rule {
	return rule{
		ok:      func(value any) bool { _, ok := value.(map[string]any); return ok },
		message: func(f string) string { return f + " must be an object" },
	}
}

// matches is @Matches(re, {message}); non-strings fail.
func matches(re *regexp.Regexp, message string) rule {
	return rule{
		ok: func(value any) bool {
			s, ok := value.(string)
			return ok && re.MatchString(s)
		},
		message: fixed(message),
	}
}

// minValue is @Min(n); an empty message uses the class-validator default.
func minValue(n float64, message string) rule {
	msg := func(f string) string {
		return f + " must not be less than " + strconv.FormatFloat(n, 'f', -1, 64)
	}
	if message != "" {
		msg = fixed(message)
	}
	return rule{
		ok: func(value any) bool {
			v, ok := numberOf(value)
			return ok && v >= n
		},
		message: msg,
	}
}

// check is a custom constraint with a fixed message (e.g. the target validator).
func check(ok func(value any) bool, message string) rule {
	return rule{ok: ok, message: fixed(message)}
}

// numberOf returns a finite JSON number (strings, even numeric ones, are not numbers).
func numberOf(value any) (float64, bool) {
	var n float64
	switch v := value.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			return 0, false
		}
		n = f
	case float64:
		n = v
	case int:
		n = float64(v)
	default:
		return 0, false
	}
	if math.IsInf(n, 0) || math.IsNaN(n) {
		return 0, false
	}
	return n, true
}

// int32Of returns an integer-valued finite JSON number within the int32 range.
func int32Of(value any) (int64, bool) {
	n, ok := numberOf(value)
	if !ok || n != math.Trunc(n) || n < math.MinInt32 || n > math.MaxInt32 {
		return 0, false
	}
	return int64(n), true
}

// intValue returns a validated integer property (int32 range, see isInt).
func intValue(body *requestBody, key string) (int64, bool) {
	value, _ := body.get(key)
	return int32Of(value)
}

// stringValue returns a string property.
func stringValue(body *requestBody, key string) (string, bool) {
	value, _ := body.get(key)
	s, ok := value.(string)
	return s, ok
}

var (
	emailLocalPart = regexp.MustCompile("^[a-zA-Z0-9!#$%&'*+\\-/=?^_`{|}~\u00A1-\uD7FF\uF900-\uFDCF\uFDF0-\uFFEF]+$")
	emailTLD       = regexp.MustCompile(`^([a-z\x{00A1}-\x{FFFF}]{2,}|xn[a-z0-9-]{2,})$`)
	emailLabel     = regexp.MustCompile(`^[a-z0-9\x{00A1}-\x{FFFF}-]+$`)
)

// validEmail follows validator.js isEmail with default options: a dot-atom local part
// (or a quoted one) of at most 64 bytes and a fully qualified domain name.
func validEmail(s string) bool {
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at == len(s)-1 || len(s) > 254 {
		return false
	}
	local, domain := s[:at], strings.ToLower(s[at+1:])
	if len(local) > 64 || len(domain) > 253 {
		return false
	}
	if !validEmailLocal(local) {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	tld := labels[len(labels)-1]
	if !emailTLD.MatchString(tld) {
		return false
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || !emailLabel.MatchString(label) ||
			strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") || strings.Contains(label, "_") {
			return false
		}
	}
	return true
}

func validEmailLocal(local string) bool {
	if strings.HasPrefix(local, `"`) && strings.HasSuffix(local, `"`) && len(local) >= 2 {
		inner := local[1 : len(local)-1]
		for _, r := range inner {
			if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
				return false
			}
		}
		return inner != ""
	}
	for _, part := range strings.Split(local, ".") {
		if part == "" || !emailLocalPart.MatchString(part) {
			return false
		}
	}
	return true
}
