// Package target validates monitor targets: public http(s) URLs that cannot reach
// localhost, the compose services or private networks. It ports the NestJS
// IsValidTarget validator and hardens it against IP literals that Node's URL parser
// would normalize (numeric IPv4 encodings, IPv4-mapped IPv6, private IPv6 ranges).
package target

import (
	"math"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

// Message is the validation message for an invalid target.
const Message = "target must be a valid public HTTP or HTTPS URL and cannot target localhost or private IP addresses"

var blockedExact = map[string]bool{
	"localhost": true, "127.0.0.1": true, "0.0.0.0": true, "::1": true, "::": true,
	"db": true, "postgres": true, "redis": true, "api": true, "worker": true, "frontend": true, "sentinel_db": true,
}

var blockedPrefixes = []string{"127.", "10.", "192.168.", "169.254.", "0."}

// domainToASCII follows the WHATWG URL "domain to ASCII" step (UTS #46, non-transitional,
// no STD3 or hyphen checks), so full-width or otherwise mapped characters become the ASCII
// name Node would see (for example "ｌｏｃａｌｈｏｓｔ" → "localhost", "127。0。0。1" → "127.0.0.1").
// MapForLookup also enables label validation, so hyphen checks are switched back off
// afterwards (CDN-style labels such as "r3---sn-abc" are valid hosts for WHATWG).
var domainToASCII = idna.New(
	idna.MapForLookup(),
	idna.Transitional(false),
	idna.StrictDomainName(false),
	idna.CheckHyphens(false),
	idna.BidiRule(),
)

// Valid reports whether value is a string holding an allowed monitor target.
func Valid(value any) bool {
	raw, ok := value.(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return false
	}
	// The WHATWG URL parser strips leading and trailing C0 controls and spaces.
	raw = strings.TrimFunc(raw, func(r rune) bool { return r <= 0x20 })

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" {
		return false
	}
	if scheme := strings.ToLower(parsed.Scheme); scheme != "http" && scheme != "https" {
		return false
	}
	if port := parsed.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n > 65535 {
			return false
		}
	}

	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" || strings.Contains(hostname, "%") {
		return false
	}
	if !strings.Contains(hostname, ":") { // IPv6 literals skip IDNA, as in WHATWG
		ascii, err := domainToASCII.ToASCII(hostname)
		if err != nil || ascii == "" {
			return false
		}
		hostname = strings.ToLower(ascii)
	}
	if blockedName(hostname) {
		return false
	}

	// Hardening beyond the NestJS rules.
	trimmed := strings.TrimSuffix(hostname, ".")
	if trimmed == "" || blockedName(trimmed) {
		return false
	}
	addr, isIP, invalid := ipLiteral(trimmed)
	if invalid {
		return false
	}
	if isIP && (blockedAddr(addr) || blockedName(addr.String())) {
		return false
	}
	return true
}

// blockedName applies the NestJS hostname rules: exact names and IPv4-looking prefixes.
func blockedName(hostname string) bool {
	if blockedExact[hostname] {
		return true
	}
	for _, prefix := range blockedPrefixes {
		if strings.HasPrefix(hostname, prefix) {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(hostname, "172."); ok {
		end := 0
		for end < len(rest) && end < 3 && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end > 0 && end < len(rest) && rest[end] == '.' {
			second, _ := strconv.Atoi(rest[:end])
			if second >= 16 && second <= 31 {
				return true
			}
		}
	}
	return false
}

var (
	// cgnat is the shared address space of carrier-grade NAT (RFC 6598).
	cgnat = netip.MustParsePrefix("100.64.0.0/10")
	// nat64 is the NAT64 well-known prefix (RFC 6052); it embeds IPv4 addresses, so the
	// whole prefix is rejected rather than decoding the embedded address.
	nat64 = netip.MustParsePrefix("64:ff9b::/96")
	// limitedBroadcast is the IPv4 limited broadcast address.
	limitedBroadcast = netip.AddrFrom4([4]byte{255, 255, 255, 255})
)

// blockedAddr rejects loopback, private (10/8, 172.16/12, 192.168/16, fc00::/7),
// link-local, unspecified, 0.0.0.0/8, CGNAT, multicast (IPv4 and IPv6), limited broadcast
// and NAT64 addresses. IPv4-mapped IPv6 forms are unmapped first, so they get the IPv4
// rules.
func blockedAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || (addr.Is4() && addr.As4()[0] == 0) ||
		addr == limitedBroadcast || cgnat.Contains(addr) || nat64.Contains(addr)
}

// ipLiteral parses hostname as an IPv6 literal or as an IPv4 address in any notation the
// WHATWG URL parser accepts (decimal, octal, hex, fewer than four parts). invalid is true
// when the host ends in a number but is not a valid IPv4 address (Node rejects the URL).
func ipLiteral(hostname string) (addr netip.Addr, isIP, invalid bool) {
	if strings.Contains(hostname, ":") {
		parsed, err := netip.ParseAddr(hostname)
		if err != nil {
			return netip.Addr{}, false, true
		}
		return parsed, true, false
	}

	parts := strings.Split(hostname, ".")
	if len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if !numericPart(parts[len(parts)-1]) {
		return netip.Addr{}, false, false
	}
	if len(parts) > 4 {
		return netip.Addr{}, false, true
	}
	numbers := make([]uint64, len(parts))
	for i, part := range parts {
		n, ok := parseIPv4Number(part)
		if !ok {
			return netip.Addr{}, false, true
		}
		numbers[i] = n
	}
	for _, n := range numbers[:len(numbers)-1] {
		if n > 255 {
			return netip.Addr{}, false, true
		}
	}
	last := numbers[len(numbers)-1]
	if float64(last) >= math.Pow(256, float64(5-len(numbers))) {
		return netip.Addr{}, false, true
	}
	ipv4 := last
	for i, n := range numbers[:len(numbers)-1] {
		ipv4 += n << (8 * (3 - i))
	}
	return netip.AddrFrom4([4]byte{byte(ipv4 >> 24), byte(ipv4 >> 16), byte(ipv4 >> 8), byte(ipv4)}), true, false
}

// numericPart implements the WHATWG "ends in a number" check for one label.
func numericPart(part string) bool {
	if part == "" {
		return false
	}
	if strings.Trim(part, "0123456789") == "" {
		return true
	}
	if len(part) >= 2 && (part[:2] == "0x" || part[:2] == "0X") {
		return strings.Trim(part[2:], "0123456789abcdefABCDEF") == ""
	}
	return false
}

func parseIPv4Number(part string) (uint64, bool) {
	if part == "" {
		return 0, false
	}
	base := 10
	switch {
	case len(part) >= 2 && (part[:2] == "0x" || part[:2] == "0X"):
		part, base = part[2:], 16
		if part == "" {
			return 0, true
		}
	case len(part) >= 2 && part[0] == '0':
		part, base = part[1:], 8
	}
	n, err := strconv.ParseUint(part, base, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
