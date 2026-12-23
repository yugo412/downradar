package checks

import (
	"context"
	"errors"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/outbound"
)

// HTTP checks a URL by asking for it. It mirrors the ping adapter's rules:
// 2xx/3xx is ok, 5xx is major, 4xx and anything else is unknown, and a network
// error or timeout is major. An expected-status option can come later without
// changing the runner or the stored shape.
type HTTP struct {
	client *outbound.Client
}

func NewHTTP(client *outbound.Client) *HTTP {
	if client == nil {
		client = outbound.NewClient(outbound.Options{})
	}
	return &HTTP{client: client}
}

func (h *HTTP) Kind() string { return KindHTTP }

func (h *HTTP) Check(ctx context.Context, target Target) Result {
	timeout := time.Duration(target.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = outbound.DefaultTimeout
	}
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	resp, err := h.client.Do(checkCtx, outbound.Request{
		Method:      target.Method,
		URL:         target.URL,
		Headers:     target.Headers,
		Body:        []byte(target.Body),
		ContentType: target.BodyType,
		AuthType:    target.AuthType,
		Username:    target.AuthUsername,
		Password:    target.AuthPassword,
		Token:       target.AuthToken,
	})
	elapsed := time.Since(start)
	if err != nil {
		return Result{
			Status:   adapters.HealthMajor,
			OK:       false,
			Duration: elapsed,
			Error:    safeError(err),
		}
	}
	return Result{
		Status:     healthForStatus(resp.StatusCode),
		OK:         true,
		HTTPStatus: resp.StatusCode,
		Duration:   elapsed,
	}
}

func healthForStatus(code int) adapters.Health {
	switch {
	case code >= 200 && code < 400:
		return adapters.HealthOK
	case code >= 500:
		return adapters.HealthMajor
	default:
		return adapters.HealthUnknown
	}
}

// safeError turns a client error into a short message fit for the fetch log,
// without exposing addresses, dial details or other internals.
func safeError(err error) string {
	switch {
	case errors.Is(err, outbound.ErrTimeout):
		return "request timed out"
	case errors.Is(err, outbound.ErrAddressNotAllowed):
		return "target address is not allowed"
	case errors.Is(err, outbound.ErrHostNotAllowed):
		return "target host is not allowed"
	case errors.Is(err, outbound.ErrTooManyRedirects):
		return "too many redirects"
	case errors.Is(err, outbound.ErrNoAddresses):
		return "host has no addresses"
	case errors.Is(err, outbound.ErrInvalidURL),
		errors.Is(err, outbound.ErrUnsupportedScheme),
		errors.Is(err, outbound.ErrNoHost),
		errors.Is(err, outbound.ErrCredentials),
		errors.Is(err, outbound.ErrURLTooLong):
		return "invalid target address"
	default:
		return "request failed"
	}
}

// DefaultRegistry returns the check kinds the site ships with.
func DefaultRegistry(client *outbound.Client) *Registry {
	return NewRegistry(NewHTTP(client))
}
