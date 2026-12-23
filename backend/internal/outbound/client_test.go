package outbound

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func lookupAddress(ip string) LookupIP {
	return func(ctx context.Context, host string) ([]net.IPAddr, error) {
		parsed := net.ParseIP(ip)
		if parsed == nil {
			return nil, fmt.Errorf("bad test ip %q", ip)
		}
		return []net.IPAddr{{IP: parsed}}, nil
	}
}

func dialTo(addr string) DialFunc {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, addr)
	}
}

func TestClientRefusesBlockedResolvedAddress(t *testing.T) {
	var dialed atomic.Bool
	cases := []struct {
		name  string
		addrs []string
	}{
		{"loopback", []string{"127.0.0.1"}},
		{"metadata", []string{"169.254.169.254"}},
		{"mixed public and private", []string{"93.184.216.34", "10.0.0.1"}},
		{"private ipv6", []string{"fc00::1"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dialed.Store(false)
			client := NewClient(Options{
				LookupIP: func(ctx context.Context, host string) ([]net.IPAddr, error) {
					addrs := make([]net.IPAddr, 0, len(tc.addrs))
					for _, raw := range tc.addrs {
						addrs = append(addrs, net.IPAddr{IP: net.ParseIP(raw)})
					}
					return addrs, nil
				},
				Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
					dialed.Store(true)
					return nil, errors.New("should not dial")
				},
			})
			_, err := client.Get(context.Background(), "http://rebind.example/")
			if !errors.Is(err, ErrAddressNotAllowed) {
				t.Fatalf("Get = %v, want ErrAddressNotAllowed", err)
			}
			if dialed.Load() {
				t.Error("a blocked address reached the dialer")
			}
		})
	}
}

// The resolver hands back a public address while the local test server actually
// listens on loopback: the dialer must receive the validated IP, not the
// hostname, and the request still carries the original Host and headers.
func TestClientDialsValidatedAddress(t *testing.T) {
	var mu sync.Mutex
	var gotHost, gotUA, gotAccept, dialAddr string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotHost = r.Host
		gotUA = r.Header.Get("User-Agent")
		gotAccept = r.Header.Get("Accept")
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	serverAddr := srv.Listener.Addr().String()

	client := NewClient(Options{
		LookupIP: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			if host != "target.example" {
				t.Errorf("lookup for %q", host)
			}
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			mu.Lock()
			dialAddr = addr
			mu.Unlock()
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, serverAddr)
		},
	})

	resp, err := client.Get(context.Background(), "http://target.example/path")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("status = %d, want 204", resp.StatusCode)
	}
	if resp.Duration <= 0 {
		t.Error("duration = 0, want the elapsed time")
	}

	mu.Lock()
	defer mu.Unlock()
	if dialAddr != "93.184.216.34:80" {
		t.Errorf("dialed %q, want the validated address 93.184.216.34:80", dialAddr)
	}
	if gotHost != "target.example" {
		t.Errorf("Host = %q, want target.example", gotHost)
	}
	if gotUA != adapters.UserAgent {
		t.Errorf("User-Agent = %q, want %q", gotUA, adapters.UserAgent)
	}
	if gotAccept != "*/*" {
		t.Errorf("Accept = %q, want */*", gotAccept)
	}
}

func TestClientFollowsAllowedRedirect(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	var finalHost string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "http://other.example/final", http.StatusFound)
			return
		}
		mu.Lock()
		finalHost = r.Host
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	serverAddr := srv.Listener.Addr().String()

	var muDial sync.Mutex
	var dials []string
	client := NewClient(Options{
		LookupIP: lookupAddress("93.184.216.34"),
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			muDial.Lock()
			dials = append(dials, addr)
			muDial.Unlock()
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, serverAddr)
		},
	})

	resp, err := client.Get(context.Background(), "http://target.example/start")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	mu.Lock()
	if hits != 2 || finalHost != "other.example" {
		t.Errorf("hits = %d, final host = %q, want 2 and other.example", hits, finalHost)
	}
	mu.Unlock()
	muDial.Lock()
	for _, addr := range dials {
		if addr != "93.184.216.34:80" {
			t.Errorf("dialed %q, want the validated address", addr)
		}
	}
	muDial.Unlock()
}

func TestClientBlocksRedirectToPrivateAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://internal.example/secret", http.StatusFound)
	}))
	defer srv.Close()
	serverAddr := srv.Listener.Addr().String()

	var mu sync.Mutex
	var dials []string
	client := NewClient(Options{
		LookupIP: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			if host == "target.example" {
				return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
			}
			if host == "internal.example" {
				return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
			}
			return nil, fmt.Errorf("unexpected host %q", host)
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			mu.Lock()
			dials = append(dials, addr)
			mu.Unlock()
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, serverAddr)
		},
	})

	_, err := client.Get(context.Background(), "http://target.example/")
	if !errors.Is(err, ErrAddressNotAllowed) {
		t.Fatalf("Get = %v, want ErrAddressNotAllowed", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, addr := range dials {
		if strings.HasPrefix(addr, "127.0.0.1") {
			t.Errorf("dialed the private redirect address %q", addr)
		}
	}
}

func TestClientBlocksRedirectToLiteralPrivateAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1/secret", http.StatusFound)
	}))
	defer srv.Close()
	serverAddr := srv.Listener.Addr().String()

	client := NewClient(Options{
		LookupIP: lookupAddress("93.184.216.34"),
		Dial:     dialTo(serverAddr),
	})
	if _, err := client.Get(context.Background(), "http://target.example/"); !errors.Is(err, ErrAddressNotAllowed) {
		t.Fatalf("Get = %v, want ErrAddressNotAllowed", err)
	}
}

func TestClientStopsAfterMaxRedirects(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/step/"))
		if n >= 10 {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/step/"+strconv.Itoa(n+1), http.StatusFound)
	}))
	defer srv.Close()
	serverAddr := srv.Listener.Addr().String()

	client := NewClient(Options{
		LookupIP:     lookupAddress("93.184.216.34"),
		Dial:         dialTo(serverAddr),
		MaxRedirects: 2,
	})
	_, err := client.Get(context.Background(), "http://chain.example/step/0")
	if !errors.Is(err, ErrTooManyRedirects) {
		t.Fatalf("Get = %v, want ErrTooManyRedirects", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 3 {
		t.Errorf("hits = %d, want 3 (initial plus two redirects)", hits)
	}
}

func TestClientTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	serverAddr := srv.Listener.Addr().String()

	client := NewClient(Options{
		LookupIP: lookupAddress("93.184.216.34"),
		Dial:     dialTo(serverAddr),
		Timeout:  50 * time.Millisecond,
	})
	_, err := client.Get(context.Background(), "http://slow.example/")
	close(release)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("Get = %v, want ErrTimeout", err)
	}
}

// A target that sends headers and then keeps the body open must not hold the
// check open: the client closes the body without reading it.
func TestClientClosesBodyWithoutReading(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1048576")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	serverAddr := srv.Listener.Addr().String()

	client := NewClient(Options{
		LookupIP: lookupAddress("93.184.216.34"),
		Dial:     dialTo(serverAddr),
		Timeout:  250 * time.Millisecond,
	})
	start := time.Now()
	resp, err := client.Get(context.Background(), "http://big.example/")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Get = %v, want the headers without waiting for the body", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if elapsed >= 200*time.Millisecond {
		t.Errorf("Get took %s; looks like it waited for the body", elapsed)
	}
}

func TestClientSendsConfiguredRequest(t *testing.T) {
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
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	client := NewClient(Options{
		LookupIP: lookupAddress("93.184.216.34"),
		Dial:     dialTo(srv.Listener.Addr().String()),
	})
	resp, err := client.Do(context.Background(), Request{
		Method:      http.MethodPost,
		URL:         "http://target.example/hook",
		Headers:     map[string]string{"X-Api-Key": "header-secret"},
		Body:        []byte(`{"ping":true}`),
		ContentType: "application/json",
		AuthType:    "bearer",
		Token:       "token-secret",
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("status = %d, want 204", resp.StatusCode)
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

func TestClientDropsConfiguredHeadersOnCrossHostRedirect(t *testing.T) {
	var mu sync.Mutex
	var gotSecret, gotAuth, gotUA string
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotSecret = r.Header.Get("X-Secret")
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer final.Close()

	finalPort := final.Listener.Addr().(*net.TCPAddr).Port
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://other.example:"+strconv.Itoa(finalPort)+"/final", http.StatusFound)
	}))
	defer start.Close()
	startPort := start.Listener.Addr().(*net.TCPAddr).Port

	client := NewClient(Options{
		LookupIP: lookupAddress("93.184.216.34"),
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			target := start.Listener.Addr().String()
			if strings.HasSuffix(addr, ":"+strconv.Itoa(finalPort)) {
				target = final.Listener.Addr().String()
			}
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, target)
		},
	})

	_, err := client.Do(context.Background(), Request{
		Method:   http.MethodGet,
		URL:      "http://target.example:" + strconv.Itoa(startPort) + "/start",
		Headers:  map[string]string{"X-Secret": "should-not-leak"},
		AuthType: "bearer",
		Token:    "should-not-leak",
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotSecret != "" || gotAuth != "" {
		t.Errorf("redirect carried the secret: X-Secret=%q Authorization=%q", gotSecret, gotAuth)
	}
	if gotUA == "" {
		t.Error("the redirect lost the site User-Agent")
	}
}
