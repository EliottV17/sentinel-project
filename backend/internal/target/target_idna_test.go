package target

import "testing"

// WHATWG URL parsing (NestJS) applies UTS #46 mapping to hostnames, so these hosts become
// blocked names there; the Go port must not be looser.
func TestValidRejectsHostnamesThatIDNAMapToBlockedNames(t *testing.T) {
	for _, raw := range []string{
		"http://ＬＯＣＡＬＨＯＳＴ/",
		"http://ｌｏｃａｌｈｏｓｔ:8000/",
		"http://127。0。0。1/",
		"http://１２７.０.０.１/",
		"http://ｄｂ:5432/",
		"http://ⓛⓞⓒⓐⓛⓗⓞⓢⓣ/",
		"http://loca\u00ADlhost/",
		"http://１０.０.０.１/",
		"http://xn--/",
	} {
		if Valid(raw) {
			t.Errorf("Valid(%q) = true, want false", raw)
		}
	}
}

func TestValidAcceptsInternationalizedPublicHostnames(t *testing.T) {
	for _, raw := range []string{
		"https://münchen.de/", "https://bücher.example/path", "https://ＥＸＡＭＰＬＥ.com/",
		// WHATWG uses CheckHyphens=false: CDN-style labels must stay accepted.
		"https://r3---sn-abc.example.com/", "https://-edge.example.com/", "https://edge-.example.com/",
	} {
		if !Valid(raw) {
			t.Errorf("Valid(%q) = false, want true", raw)
		}
	}
}
