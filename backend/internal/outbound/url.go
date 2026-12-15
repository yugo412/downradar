// Package outbound holds the rules for asking an address somebody typed for
// itself: what a URL target may look like, which addresses are allowed, and the
// client that connects to only those addresses.
package outbound

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// MaxURLLength keeps a submitted address small enough to store and log without
// letting a huge string travel through validation.
const MaxURLLength = 2048

var (
	ErrInvalidURL        = errors.New("invalid url")
	ErrUnsupportedScheme = errors.New("scheme is not supported (http/https only)")
	ErrNoHost            = errors.New("url has no host")
	ErrCredentials       = errors.New("url must not include credentials")
	ErrURLTooLong        = errors.New("url is too long")
	ErrHostNotAllowed    = errors.New("host is not allowed")
	ErrAddressNotAllowed = errors.New("internal address is not allowed")
	ErrNoAddresses       = errors.New("host has no addresses")
	ErrTooManyRedirects  = errors.New("too many redirects")
	ErrTimeout           = errors.New("request timed out")
)

// ValidateURL checks that raw is an http or https address with a host that is
// safe to hand to the outbound client. A literal internal address is refused
// here; a hostname is checked again after resolution, before anything is
// dialled.
func ValidateURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return ErrInvalidURL
	}
	if len(raw) > MaxURLLength {
		return fmt.Errorf("%w: at most %d characters", ErrURLTooLong, MaxURLLength)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: %q", ErrUnsupportedScheme, u.Scheme)
	}
	if u.User != nil {
		return ErrCredentials
	}
	host := u.Hostname()
	if host == "" {
		return ErrNoHost
	}
	if strings.Contains(host, "%") {
		return fmt.Errorf("%w: %q", ErrHostNotAllowed, host)
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "" {
		return ErrNoHost
	}
	if lower == "localhost" ||
		strings.HasSuffix(lower, ".localhost") ||
		strings.HasSuffix(lower, ".local") ||
		strings.HasSuffix(lower, ".internal") {
		return fmt.Errorf("%w: %q", ErrHostNotAllowed, host)
	}
	if ip := net.ParseIP(lower); ip != nil && !IsAllowedIP(ip) {
		return fmt.Errorf("%w: %q", ErrAddressNotAllowed, host)
	}
	return nil
}

var blockedIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // this network
	netip.MustParsePrefix("10.0.0.0/8"),      // private
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // link-local, including cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // private
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relay
	netip.MustParsePrefix("192.168.0.0/16"),  // private
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("224.0.0.0/4"),     // multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved and broadcast
}

var blockedIPv6 = []netip.Prefix{
	netip.MustParsePrefix("::/96"),         // unspecified, loopback and IPv4-compatible
	netip.MustParsePrefix("64:ff9b::/96"),  // NAT64 well-known prefix
	netip.MustParsePrefix("100::/64"),      // discard-only
	netip.MustParsePrefix("2001::/32"),     // Teredo
	netip.MustParsePrefix("2001:db8::/32"), // documentation
	netip.MustParsePrefix("2002::/16"),     // 6to4
	netip.MustParsePrefix("fc00::/7"),      // unique local
	netip.MustParsePrefix("fe80::/10"),     // link-local unicast
	netip.MustParsePrefix("fec0::/10"),     // site-local (deprecated)
	netip.MustParsePrefix("ff00::/8"),      // multicast
}

// IsAllowedIP reports whether addr is a public unicast address a monitor may
// connect to. IPv4-mapped IPv6 addresses are judged as the IPv4 address they
// carry.
func IsAllowedIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsUnspecified() ||
		addr.IsMulticast() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() {
		return false
	}
	prefixes := blockedIPv6
	if addr.Is4() {
		prefixes = blockedIPv4
	}
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}
