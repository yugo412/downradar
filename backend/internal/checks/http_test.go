package checks

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
	"downradar.info/backend/internal/outbound"
)

func localHTTPClient(srv *httptest.Server) *outbound.Client {
	addr := srv.Listener.Addr().String()
	return outbound.NewClient(outbound.Options{
		LookupIP: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, addr)
		},
	})
}

func TestHTTPCheckStatusMapping(t *testing.T) {
	var mu sync.Mutex
	var gotUA, gotAccept, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" && r.Method == http.MethodGet {
			mu.Lock()
			gotUA = r.Header.Get("User-Agent")
			gotAccept = r.Header.Get("Accept")
			gotMethod = r.Method
			mu.Unlock()
		}
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/error":
			w.WriteHeader(http.StatusInternalServerError)
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	defer srv.Close()

	checker := NewHTTP(localHTTPClient(srv))

	cases := []struct {
		name       string
		path       string
		timeoutMS  int
		wantStatus adapters.Health
		wantOK     bool
		wantHTTP   int
		wantErr    string
	}{
		{"ok", "/ok", 0, adapters.HealthOK, true, 200, ""},
		{"redirect followed", "/redirect", 0, adapters.HealthOK, true, 200, ""},
		{"not found", "/missing", 0, adapters.HealthUnknown, true, 404, ""},
		{"server error", "/error", 0, adapters.HealthMajor, true, 500, ""},
		{"timeout", "/slow", 50, adapters.HealthMajor, false, 0, "request timed out"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			result := checker.Check(context.Background(), Target{
				URL:       "http://monitor.example" + tc.path,
				TimeoutMS: tc.timeoutMS,
			})
			if result.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", result.Status, tc.wantStatus)
			}
			if result.OK != tc.wantOK {
				t.Errorf("OK = %v, want %v", result.OK, tc.wantOK)
			}
			if result.HTTPStatus != tc.wantHTTP {
				t.Errorf("HTTPStatus = %d, want %d", result.HTTPStatus, tc.wantHTTP)
			}
			if result.Error != tc.wantErr {
				t.Errorf("Error = %q, want %q", result.Error, tc.wantErr)
			}
			if result.Duration <= 0 {
				t.Error("Duration = 0, want the elapsed time")
			}
			if tc.timeoutMS > 0 && time.Since(start) > time.Second {
				t.Errorf("timeout case took %s, want the per-check timeout to stop it", time.Since(start))
			}
		})
	}

	mu.Lock()
	defer mu.Unlock()
	if gotMethod != http.MethodGet || gotUA != adapters.UserAgent || gotAccept != "*/*" {
		t.Errorf("request = %s UA=%q Accept=%q, want GET with the site User-Agent and */*",
			gotMethod, gotUA, gotAccept)
	}
}

// A check that cannot reach the target reports major and a short error without
// exposing the client's internal details.
func TestHTTPCheckNetworkErrorIsMajorAndSafe(t *testing.T) {
	client := outbound.NewClient(outbound.Options{
		LookupIP: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return nil, errors.New("dial tcp 10.9.8.7:443: secret internal detail")
		},
	})
	result := NewHTTP(client).Check(context.Background(), Target{URL: "http://down.example/"})
	if result.Status != adapters.HealthMajor {
		t.Errorf("Status = %q, want major", result.Status)
	}
	if result.OK {
		t.Error("OK = true, want false for a network error")
	}
	if result.Error != "request failed" {
		t.Errorf("Error = %q, want the safe generic message", result.Error)
	}
}

type fakeChecker struct{ kind string }

func (f fakeChecker) Kind() string { return f.kind }
func (f fakeChecker) Check(context.Context, Target) Result {
	return Result{Status: adapters.HealthOK, OK: true}
}

func TestRegistryFindsRegisteredKinds(t *testing.T) {
	registry := NewRegistry(fakeChecker{"http"}, fakeChecker{"ssl"})
	if checker, ok := registry.Get("http"); !ok || checker.Kind() != "http" {
		t.Errorf("Get(http) = %v, %v", checker, ok)
	}
	if _, ok := registry.Get("ssl"); !ok {
		t.Error("Get(ssl) did not find the registered kind")
	}
	if _, ok := registry.Get("missing"); ok {
		t.Error("Get(missing) found an unregistered kind")
	}

	defaults := DefaultRegistry(nil)
	if _, ok := defaults.Get(KindHTTP); !ok {
		t.Error("DefaultRegistry does not have the http kind")
	}
}

func TestHTTPCheckSendsConfiguredRequest(t *testing.T) {
	var mu sync.Mutex
	var gotMethod, gotKey, gotAuth, gotType, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotMethod = r.Method
		gotKey = r.Header.Get("X-Api-Key")
		gotAuth = r.Header.Get("Authorization")
		gotType = r.Header.Get("Content-Type")
		gotBody = string(body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	result := NewHTTP(localHTTPClient(srv)).Check(context.Background(), Target{
		URL:       "http://monitor.example/hook",
		Method:    http.MethodPost,
		Headers:   map[string]string{"X-Api-Key": "header-secret"},
		AuthType:  "bearer",
		AuthToken: "token-secret",
		Body:      `{"ping":true}`,
		BodyType:  "application/json",
	})
	if !result.OK || result.Status != adapters.HealthOK {
		t.Errorf("result = %+v", result)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotMethod != http.MethodPost || gotKey != "header-secret" || gotAuth != "Bearer token-secret" {
		t.Errorf("request = %s key=%q auth=%q", gotMethod, gotKey, gotAuth)
	}
	if gotType != "application/json" || gotBody != `{"ping":true}` {
		t.Errorf("body = type %q, %q", gotType, gotBody)
	}
}
