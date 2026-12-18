package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// A monitor component asks its URL with a configurable request: a method, custom
// headers, basic or bearer auth, an optional POST body and its own interval. The
// header values and auth credentials are sealed with the app key before they
// reach the database, the way alert channel secrets are, and reads only ever
// return what a page may show: header names, the auth type and whether a body
// is set.
const (
	CheckMethodGet  = "GET"
	CheckMethodPost = "POST"
	CheckMethodHead = "HEAD"

	CheckAuthNone   = "none"
	CheckAuthBasic  = "basic"
	CheckAuthBearer = "bearer"

	MaxComponentHeaders      = 10
	MaxComponentHeaderName   = 64
	MaxComponentHeaderValue  = 500
	MaxComponentBodyBytes    = 16 << 10
	MaxComponentAuthUsername = 200
	MaxComponentAuthPassword = 500
	MaxComponentAuthToken    = 2000
	MinComponentInterval     = 60
)

var (
	ErrMonitorMethod            = errors.New("store: that request method is not offered")
	ErrMonitorHeader            = errors.New("store: that request header is not allowed")
	ErrMonitorAuth              = errors.New("store: that authentication setting is not valid")
	ErrMonitorBody              = errors.New("store: that request body is not valid")
	ErrMonitorComponentInterval = errors.New("store: that component interval is not offered")
	ErrMonitorNoAppKey          = errors.New("store: the app key is not configured")
)

// MonitorAuth is the opened credential set of a basic or bearer check.
type MonitorAuth struct {
	Type     string `json:"type"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Token    string `json:"token,omitempty"`
}

var blockedRequestHeaders = map[string]bool{
	"host":                true,
	"content-length":      true,
	"connection":          true,
	"transfer-encoding":   true,
	"upgrade":             true,
	"te":                  true,
	"trailer":             true,
	"proxy-authorization": true,
	"proxy-authenticate":  true,
	"proxy-connection":    true,
	"keep-alive":          true,
	"authorization":       true,
}

func validHeaderName(name string) bool {
	if name == "" || len(name) > MaxComponentHeaderName {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", r):
		default:
			return false
		}
	}
	return true
}

func normalizeRequestHeaders(in map[string]string) (map[string]string, error) {
	if in == nil {
		return nil, nil
	}
	if len(in) > MaxComponentHeaders {
		return nil, fmt.Errorf("%w: at most %d headers are allowed", ErrMonitorHeader, MaxComponentHeaders)
	}
	out := make(map[string]string, len(in))
	for rawName, rawValue := range in {
		name := strings.TrimSpace(rawName)
		lower := strings.ToLower(name)
		if blockedRequestHeaders[lower] {
			return nil, fmt.Errorf("%w: %s is managed by the check itself", ErrMonitorHeader, name)
		}
		if !validHeaderName(name) {
			return nil, fmt.Errorf("%w: %q is not a valid header name", ErrMonitorHeader, name)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("%w: %s is set twice", ErrMonitorHeader, name)
		}
		if utf8.RuneCountInString(rawValue) > MaxComponentHeaderValue {
			return nil, fmt.Errorf("%w: %s is longer than %d characters", ErrMonitorHeader, name, MaxComponentHeaderValue)
		}
		for _, r := range rawValue {
			if r == '\r' || r == '\n' || r == 0 {
				return nil, fmt.Errorf("%w: %s contains a control character", ErrMonitorHeader, name)
			}
		}
		out[name] = rawValue
	}
	return out, nil
}

func validBodyType(value string) bool {
	switch value {
	case "application/json", "text/plain", "application/x-www-form-urlencoded":
		return true
	}
	return false
}

// normalizeMonitorRequest validates the request half of a component and fills
// its defaults. It leaves the auth fields empty when the caller did not choose
// an auth type; the store merges that with what the row already carries.
func normalizeMonitorRequest(in MonitorComponentInput) (MonitorComponentInput, error) {
	out := in

	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method != "" {
		switch method {
		case CheckMethodGet, CheckMethodPost, CheckMethodHead:
		default:
			return MonitorComponentInput{}, ErrMonitorMethod
		}
	}
	out.Method = method

	headers, err := normalizeRequestHeaders(in.Headers)
	if err != nil {
		return MonitorComponentInput{}, err
	}
	out.Headers = headers

	authType := strings.ToLower(strings.TrimSpace(in.AuthType))
	switch authType {
	case "":
		// No choice means "leave the stored credential alone" on an update and
		// "no credential" on a new component; the store decides which.
	case CheckAuthNone:
		out.AuthUsername, out.AuthPassword, out.AuthToken = "", "", ""
	case CheckAuthBasic:
		if utf8.RuneCountInString(in.AuthUsername) > MaxComponentAuthUsername ||
			utf8.RuneCountInString(in.AuthPassword) > MaxComponentAuthPassword {
			return MonitorComponentInput{}, fmt.Errorf("%w: the basic credentials are too long", ErrMonitorAuth)
		}
	case CheckAuthBearer:
		if utf8.RuneCountInString(in.AuthToken) > MaxComponentAuthToken {
			return MonitorComponentInput{}, fmt.Errorf("%w: the bearer token is too long", ErrMonitorAuth)
		}
	default:
		return MonitorComponentInput{}, ErrMonitorAuth
	}
	out.AuthType = authType

	if method != CheckMethodPost {
		out.Body = ""
		out.BodyType = ""
	} else if in.Body != "" {
		if len(in.Body) > MaxComponentBodyBytes {
			return MonitorComponentInput{}, fmt.Errorf("%w: the body is larger than %d bytes", ErrMonitorBody, MaxComponentBodyBytes)
		}
		bodyType := strings.ToLower(strings.TrimSpace(in.BodyType))
		if bodyType == "" {
			bodyType = "application/json"
		}
		if !validBodyType(bodyType) {
			return MonitorComponentInput{}, fmt.Errorf("%w: the content type must be json, text or a form", ErrMonitorBody)
		}
		out.BodyType = bodyType
	} else {
		out.BodyType = ""
	}

	if in.IntervalSeconds != nil {
		seconds := *in.IntervalSeconds
		if !ValidMonitorInterval(seconds) || seconds < MinComponentInterval {
			return MonitorComponentInput{}, ErrMonitorComponentInterval
		}
		out.IntervalSeconds = &seconds
	}

	return out, nil
}

// sealHeaders seals a header map for storage. An empty map is stored as null,
// so the read path can tell "no headers" from a sealed empty object.
func (s *Store) sealHeaders(headers map[string]string) (*string, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	if s.secrets == nil {
		return nil, ErrMonitorNoAppKey
	}
	encoded, err := json.Marshal(headers)
	if err != nil {
		return nil, fmt.Errorf("monitors: encode headers: %w", err)
	}
	sealed, err := s.sealSettings(encoded)
	if err != nil {
		return nil, err
	}
	value := string(sealed)
	return &value, nil
}

// openHeaders decrypts stored headers. A legacy plaintext object is read as it
// is, the same way the settings envelope does it.
func (s *Store) openHeaders(raw *string) (map[string]string, error) {
	if raw == nil || *raw == "" {
		return map[string]string{}, nil
	}
	plain, err := s.openSettings([]byte(*raw))
	if err != nil {
		return nil, err
	}
	var headers map[string]string
	if err := json.Unmarshal(plain, &headers); err != nil {
		return nil, fmt.Errorf("monitors: decode headers: %w", err)
	}
	if headers == nil {
		headers = map[string]string{}
	}
	return headers, nil
}

func headerNames(headers map[string]string) []string {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (s *Store) sealAuth(auth MonitorAuth) (*string, error) {
	if auth.Type == CheckAuthNone || auth.Type == "" {
		return nil, nil
	}
	if s.secrets == nil {
		return nil, ErrMonitorNoAppKey
	}
	encoded, err := json.Marshal(auth)
	if err != nil {
		return nil, fmt.Errorf("monitors: encode auth: %w", err)
	}
	sealed, err := s.sealSettings(encoded)
	if err != nil {
		return nil, err
	}
	value := string(sealed)
	return &value, nil
}

func (s *Store) openAuth(raw *string) (MonitorAuth, error) {
	if raw == nil || *raw == "" {
		return MonitorAuth{Type: CheckAuthNone}, nil
	}
	plain, err := s.openSettings([]byte(*raw))
	if err != nil {
		return MonitorAuth{}, err
	}
	var auth MonitorAuth
	if err := json.Unmarshal(plain, &auth); err != nil {
		return MonitorAuth{}, fmt.Errorf("monitors: decode auth: %w", err)
	}
	if auth.Type == "" {
		auth.Type = CheckAuthNone
	}
	return auth, nil
}

func validAuthCredentials(auth MonitorAuth) error {
	switch auth.Type {
	case "", CheckAuthNone:
		return nil
	case CheckAuthBasic:
		if auth.Username == "" || auth.Password == "" {
			return fmt.Errorf("%w: basic auth needs a username and a password", ErrMonitorAuth)
		}
	case CheckAuthBearer:
		if auth.Token == "" {
			return fmt.Errorf("%w: bearer auth needs a token", ErrMonitorAuth)
		}
	default:
		return ErrMonitorAuth
	}
	return nil
}
