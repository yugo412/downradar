package outbound

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"downradar.info/backend/internal/adapters"
)

const (
	DefaultTimeout      = 10 * time.Second
	DefaultMaxRedirects = 5
)

// LookupIP resolves a hostname to addresses. net.DefaultResolver's LookupIPAddr
// is the real one; tests hand in their own.
type LookupIP func(ctx context.Context, host string) ([]net.IPAddr, error)

// DialFunc opens the connection once the address has been validated. It is
// separate so a test can point a validated public address at a local server,
// and so every dial still passes through the same check.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Options configures a monitor client. Zero values take the defaults.
type Options struct {
	LookupIP     LookupIP
	Dial         DialFunc
	Timeout      time.Duration
	MaxRedirects int
	UserAgent    string
}

// Client asks user-supplied URLs for themselves without trusting where the
// hostname points or where a redirect sends it.
type Client struct {
	lookup       LookupIP
	dial         DialFunc
	timeout      time.Duration
	maxRedirects int
	userAgent    string
	http         *http.Client
}

// Response is what came back for a request: only the status code is kept, since
// a ping is about whether the page answers, not about what it says.
type Response struct {
	StatusCode int
	Duration   time.Duration
}

// Request is one check a component asks for. The zero auth type sends no
// credential, and an empty method is a GET.
type Request struct {
	Method      string
	URL         string
	Headers     map[string]string
	Body        []byte
	ContentType string
	AuthType    string
	Username    string
	Password    string
	Token       string
}

// NewClient builds a client whose transport never uses an environment proxy and
// dials only addresses IsAllowedIP accepts.
func NewClient(opts Options) *Client {
	lookup := opts.LookupIP
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]net.IPAddr, error) {
			return net.DefaultResolver.LookupIPAddr(ctx, host)
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	dial := opts.Dial
	if dial == nil {
		dial = dialer.DialContext
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	maxRedirects := opts.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = DefaultMaxRedirects
	}
	userAgent := opts.UserAgent
	if userAgent == "" {
		userAgent = adapters.UserAgent
	}

	c := &Client{
		lookup:       lookup,
		dial:         dial,
		timeout:      timeout,
		maxRedirects: maxRedirects,
		userAgent:    userAgent,
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Never let HTTP_PROXY and friends carry a user-supplied address around
	// the address check.
	transport.Proxy = nil
	transport.DialContext = c.dialContext
	// A redirect must be re-checked before it is followed, and a long chain is
	// refused rather than allowed to wander.
	c.http = &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > c.maxRedirects {
				return ErrTooManyRedirects
			}
			return ValidateURL(req.URL.String())
		},
	}
	return c
}

// Get asks rawURL for itself. The response body is closed without being read,
// and any error means the check failed rather than the server being at fault.
func (c *Client) Get(ctx context.Context, rawURL string) (Response, error) {
	return c.Do(ctx, Request{Method: http.MethodGet, URL: rawURL})
}

// Do sends one configured check. A redirect to another host drops the request's
// own headers and Authorization, so a protected URL cannot leak its secret to a
// third party.
func (c *Client) Do(ctx context.Context, request Request) (Response, error) {
	if err := ValidateURL(request.URL); err != nil {
		return Response{}, err
	}
	// An explicit deadline (a per-component timeout) wins; otherwise the
	// client's own default caps the request.
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	method := request.Method
	if method == "" {
		method = http.MethodGet
	}
	var body *bytes.Reader
	if len(request.Body) > 0 {
		body = bytes.NewReader(request.Body)
	}
	var reader io.Reader
	if body != nil {
		reader = body
	}
	req, err := http.NewRequestWithContext(ctx, method, request.URL, reader)
	if err != nil {
		return Response{}, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", c.userAgent)
	if len(request.Body) > 0 && request.ContentType != "" {
		req.Header.Set("Content-Type", request.ContentType)
	}
	for name, value := range request.Headers {
		req.Header.Set(name, value)
	}
	switch request.AuthType {
	case "basic":
		req.SetBasicAuth(request.Username, request.Password)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+request.Token)
	}

	httpClient := *c.http
	httpClient.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) > c.maxRedirects {
			return ErrTooManyRedirects
		}
		if err := ValidateURL(next.URL.String()); err != nil {
			return err
		}
		if via[0].URL.Host != next.URL.Host {
			for name := range request.Headers {
				next.Header.Del(name)
			}
			next.Header.Del("Authorization")
		}
		return nil
	}

	start := time.Now()
	resp, err := httpClient.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		if isTimeout(err) {
			return Response{Duration: elapsed}, ErrTimeout
		}
		return Response{Duration: elapsed}, err
	}
	// Only the headers matter; closing the body stops the transfer here.
	_ = resp.Body.Close()
	return Response{StatusCode: resp.StatusCode, Duration: elapsed}, nil
}

func (c *Client) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("outbound: split address: %w", err)
	}

	addrs, err := c.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		if !IsAllowedIP(addr.IP) {
			return nil, ErrAddressNotAllowed
		}
	}

	var lastErr error
	for _, addr := range addrs {
		conn, err := c.dial(ctx, network, net.JoinHostPort(addr.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return nil, ErrNoAddresses
	}
	return nil, lastErr
}

func (c *Client) resolve(ctx context.Context, host string) ([]net.IPAddr, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IPAddr{{IP: ip}}, nil
	}
	addrs, err := c.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, ErrNoAddresses
	}
	return addrs, nil
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
