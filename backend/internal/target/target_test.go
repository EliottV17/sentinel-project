package target

import "testing"

func TestMessage(t *testing.T) {
	want := "target must be a valid public HTTP or HTTPS URL and cannot target localhost or private IP addresses"
	if Message != want {
		t.Fatalf("Message = %q, want %q", Message, want)
	}
}

func TestValidAcceptsPublicURLs(t *testing.T) {
	for _, value := range []string{
		"https://google.com",
		"https://api.github.com/status",
		"http://example.com:8080/health",
		"https://my-portfolio.dev",
		"HTTPS://Example.COM/Path?q=1#frag",
		"https://user:pw@example.com/",
		"http://8.8.8.8/",
		"http://172.15.0.1/",
		"http://172.32.0.1/",
		"https://[2001:4860:4860::8888]/",
		" https://example.com ",
	} {
		if !Valid(value) {
			t.Errorf("Valid(%q) = false, want true", value)
		}
	}
}

func TestValidRejectsNonStringsBlankAndBadSchemes(t *testing.T) {
	for _, value := range []any{nil, 42, true, map[string]any{}, "", "   ",
		"ftp://example.com", "file:///etc/passwd", "gopher://example.com", "javascript:alert(1)",
		"not-a-url", "http://", "https://", "http://example.com:99999/", "//example.com"} {
		if Valid(value) {
			t.Errorf("Valid(%#v) = true, want false", value)
		}
	}
}

func TestValidRejectsBlockedHostsFromContract(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "0.0.0.0", "[::1]", "[::]", "db", "postgres", "redis",
		"api", "worker", "frontend", "sentinel_db", "LOCALHOST", "Db"} {
		for _, value := range []string{"http://" + host, "https://" + host + ":8443/path"} {
			if Valid(value) {
				t.Errorf("Valid(%q) = true, want false", value)
			}
		}
	}
}

func TestValidRejectsBlockedPrefixes(t *testing.T) {
	for _, value := range []string{
		"http://127.0.0.2/", "http://127.1.2.3:8000", "http://10.0.0.1/admin", "http://10.255.255.255",
		"http://192.168.1.1", "http://169.254.169.254/latest/meta-data", "http://0.1.2.3/",
		"http://172.16.0.1/", "http://172.18.0.2:5432", "http://172.31.255.255/",
		// Prefix rules apply to names too, exactly like the NestJS validator.
		"http://10.example.com/", "http://172.20.example.com/",
	} {
		if Valid(value) {
			t.Errorf("Valid(%q) = true, want false", value)
		}
	}
}

func TestValidRejectsOriginalNestCases(t *testing.T) {
	for _, value := range []string{
		"http://localhost:8000", "http://localhost/api", "http://127.0.0.1:8000", "http://127.0.0.1/status",
		"http://169.254.169.254/latest/meta-data", "http://10.0.0.1/admin", "http://192.168.1.1",
		"http://172.18.0.2:5432", "http://db:5432", "http://api:8000", "http://redis:6379",
	} {
		if Valid(value) {
			t.Errorf("Valid(%q) = true, want false", value)
		}
	}
}

func TestValidHardeningRejectsIPLiteralsAndEncodings(t *testing.T) {
	for _, value := range []string{
		"http://localhost./",               // trailing dot
		"http://local%68ost/",              // percent-encoded host
		"http://2130706433/",               // decimal 127.0.0.1
		"http://0x7f000001/",               // hex 127.0.0.1
		"http://0x7f.1/",                   // short hex form
		"http://017700000001/",             // octal 127.0.0.1
		"http://0177.0.0.1/",               // octal first octet
		"http://167772161/",                // decimal 10.0.0.1
		"http://[::ffff:127.0.0.1]/",       // IPv4-mapped loopback
		"http://[::ffff:7f00:1]/",          // same, normalized
		"http://[fe80::1]/",                // link-local
		"http://[fd00::1]/",                // unique local
		"http://[0:0:0:0:0:0:0:1]/",        // expanded loopback
		"http://1.2.3.999/",                // invalid IPv4 (Node rejects the URL)
		"http://[::ffff:169.254.169.254]/", // mapped metadata address
	} {
		if Valid(value) {
			t.Errorf("Valid(%q) = true, want false", value)
		}
	}
}

func TestValidHardeningRejectsSpecialPurposeRanges(t *testing.T) {
	for name, values := range map[string][]string{
		"CGNAT 100.64.0.0/10":   {"http://100.64.0.0/", "http://100.64.0.1/", "http://100.100.100.200/", "http://100.127.255.255/"},
		"IPv4 multicast":        {"http://224.0.0.1/", "http://239.255.255.250/"},
		"IPv6 multicast":        {"http://[ff02::1]/", "http://[ff05::2]/", "http://[ff0e::1]/"},
		"limited broadcast":     {"http://255.255.255.255/", "http://4294967295/", "http://0xffffffff/"},
		"NAT64 64:ff9b::/96":    {"http://[64:ff9b::7f00:1]/", "http://[64:ff9b::a00:1]/", "http://[64:ff9b::808:808]/"},
		"unique local fc00::/7": {"http://[fc00::1]/", "http://[fdff:ffff::1]/"},
		"IPv4-mapped forms": {"http://[::ffff:100.64.0.1]/", "http://[::ffff:224.0.0.1]/",
			"http://[::ffff:255.255.255.255]/", "http://[::ffff:10.0.0.1]/", "http://[::ffff:192.168.0.1]/"},
	} {
		for _, value := range values {
			if Valid(value) {
				t.Errorf("%s: Valid(%q) = true, want false", name, value)
			}
		}
	}
}

func TestValidAcceptsAddressesNextToSpecialPurposeRanges(t *testing.T) {
	for _, value := range []string{
		"http://100.63.255.255/", "http://100.128.0.0/", // around CGNAT
		"http://223.255.255.255/",      // just below IPv4 multicast
		"http://[64:ff9b:1::808:808]/", // outside the /96 well-known prefix
		"http://[fe00::1]/",            // outside fc00::/7 and link-local
		"http://[::ffff:8.8.8.8]/",     // mapped public address
	} {
		if !Valid(value) {
			t.Errorf("Valid(%q) = false, want true", value)
		}
	}
}
