package outbound

import (
	"errors"
	"net"
	"strings"
	"testing"
)

func TestValidateURL(t *testing.T) {
	good := []string{
		"https://status.example.com",
		"http://status.example.com/api",
		"https://status.example.com:8443/x",
		"https://Example.COM/path?q=1#frag",
		"http://[2606:4700:4700::1111]/",
	}
	for _, raw := range good {
		if err := ValidateURL(raw); err != nil {
			t.Errorf("ValidateURL(%q) = %v, want no error", raw, err)
		}
	}

	bad := []struct {
		raw  string
		want error
	}{
		{"", ErrInvalidURL},
		{"   ", ErrInvalidURL},
		{"https://example.com/%zz", ErrInvalidURL},
		{"https://example.com/" + strings.Repeat("a", MaxURLLength), ErrURLTooLong},
		{"file:///etc/passwd", ErrUnsupportedScheme},
		{"ftp://example.com", ErrUnsupportedScheme},
		{"https://", ErrNoHost},
		{"http:///path", ErrNoHost},
		{"https://user:pass@example.com/", ErrCredentials},
		{"https://user@example.com/", ErrCredentials},
		{"http://localhost/", ErrHostNotAllowed},
		{"http://localhost./", ErrHostNotAllowed},
		{"http://foo.localhost/", ErrHostNotAllowed},
		{"http://foo.local/", ErrHostNotAllowed},
		{"http://foo.internal/", ErrHostNotAllowed},
		{"http://foo.internal./", ErrHostNotAllowed},
		{"http://127.0.0.1:8080", ErrAddressNotAllowed},
		{"http://10.1.2.3/", ErrAddressNotAllowed},
		{"http://172.16.0.1/", ErrAddressNotAllowed},
		{"http://192.168.1.1/", ErrAddressNotAllowed},
		{"http://169.254.169.254/latest/meta-data/", ErrAddressNotAllowed},
		{"http://100.64.0.1/", ErrAddressNotAllowed},
		{"http://0.0.0.0/", ErrAddressNotAllowed},
		{"http://224.0.0.1/", ErrAddressNotAllowed},
		{"http://255.255.255.255/", ErrAddressNotAllowed},
		{"http://192.0.2.1/", ErrAddressNotAllowed},
		{"http://198.18.0.1/", ErrAddressNotAllowed},
		{"http://[::1]/", ErrAddressNotAllowed},
		{"http://[::]/", ErrAddressNotAllowed},
		{"http://[fc00::1]/", ErrAddressNotAllowed},
		{"http://[fd12:3456::1]/", ErrAddressNotAllowed},
		{"http://[fe80::1]/", ErrAddressNotAllowed},
		{"http://[ff02::1]/", ErrAddressNotAllowed},
		{"http://[2001:db8::1]/", ErrAddressNotAllowed},
		{"http://[::ffff:127.0.0.1]/", ErrAddressNotAllowed},
		{"http://[::ffff:169.254.169.254]/", ErrAddressNotAllowed},
		{"http://[64:ff9b::7f00:1]/", ErrAddressNotAllowed},
	}

	for _, tc := range bad {
		err := ValidateURL(tc.raw)
		if !errors.Is(err, tc.want) {
			t.Errorf("ValidateURL(%q) = %v, want %v", tc.raw, err, tc.want)
		}
	}
}

func TestIsAllowedIP(t *testing.T) {
	allowed := []string{
		"8.8.8.8",
		"93.184.216.34",
		"1.1.1.1",
		"2606:4700:4700::1111",
		"2001:4860:4860::8888",
	}
	for _, raw := range allowed {
		if !IsAllowedIP(net.ParseIP(raw)) {
			t.Errorf("IsAllowedIP(%s) = false, want true", raw)
		}
	}

	blocked := []string{
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.0.1",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"224.0.0.1",
		"255.255.255.255",
		"192.0.2.1",
		"198.51.100.1",
		"203.0.113.1",
		"198.18.0.1",
		"::1",
		"::",
		"fc00::1",
		"fd00::1",
		"fe80::1",
		"ff02::1",
		"2001:db8::1",
		"::ffff:127.0.0.1",
		"::ffff:10.0.0.1",
		"2002:7f00:1::",
		"64:ff9b::7f00:1",
		"fec0::1",
	}
	for _, raw := range blocked {
		if IsAllowedIP(net.ParseIP(raw)) {
			t.Errorf("IsAllowedIP(%s) = true, want false", raw)
		}
	}

	if IsAllowedIP(nil) {
		t.Error("IsAllowedIP(nil) = true, want false")
	}
	if IsAllowedIP(net.IP{1, 2, 3}) {
		t.Error("IsAllowedIP(short ip) = true, want false")
	}
}
