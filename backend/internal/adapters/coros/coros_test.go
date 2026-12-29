package coros

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"downradar.info/backend/internal/adapters"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return body
}

type testState struct {
	mu       sync.Mutex
	pageHits int
	apiHits  int
	queries  []string
	tokens   []string
}

func (s *testState) recordPage() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pageHits++
	return s.pageHits
}

func (s *testState) recordAPI(query, token string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiHits++
	s.queries = append(s.queries, query)
	s.tokens = append(s.tokens, token)
	return s.apiHits
}

func (s *testState) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageHits, s.apiHits
}

// serveCoros serves a page that sets csrfToken and an API that requires the
// same value in both the cookie and the header. The token can change per page
// load, and the API decides which tokens it accepts.
func serveCoros(t *testing.T, tokens func(int) string, accept func(token string) bool, api func(r *http.Request) (int, string)) (*httptest.Server, *Coros, *testState) {
	t.Helper()
	state := &testState{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			hit := state.recordPage()
			token := tokens(hit)
			if token != "" {
				http.SetCookie(w, &http.Cookie{Name: "csrfToken", Value: token, Path: "/", Secure: true})
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html><title>COROS Server Status</title>"))
		case "/api/server/status":
			cookie, err := r.Cookie("csrfToken")
			token := ""
			if err == nil {
				token = cookie.Value
			}
			hit := state.recordAPI(r.URL.RawQuery, r.Header.Get("x-csrf-token"))
			if r.Header.Get("User-Agent") == "" {
				t.Error("empty User-Agent")
			}
			if r.URL.Query().Get("regionId") == "" {
				t.Errorf("request %d has no regionId", hit)
			}
			if token == "" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"missing csrf token"}`))
				return
			}
			if r.Header.Get("x-csrf-token") != token {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"invalid csrf token"}`))
				return
			}
			if accept != nil && !accept(token) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"invalid csrf token"}`))
				return
			}
			status, body := api(r)
			w.Header().Set("Content-Type", "application/json")
			if status != 0 {
				w.WriteHeader(status)
			}
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, NewCoros(srv.Client()), state
}

func jsonServer(t *testing.T, body string) (*httptest.Server, *Coros, *testState) {
	t.Helper()
	return serveCoros(t,
		func(int) string { return "test-token" },
		func(string) bool { return true },
		func(*http.Request) (int, string) { return http.StatusOK, body },
	)
}

func TestCorosFetchFixtures(t *testing.T) {
	cases := []struct {
		name       string
		endpoint   string
		fixture    string
		regionID   string
		pageID     string
		global     adapters.Health
		components int
		timestamp  int64
	}{
		{
			name: "us", endpoint: "us", fixture: "us.json", regionID: "1",
			pageID: "coros.com/status/us", global: adapters.HealthDegraded,
			components: 20, timestamp: 1798526416,
		},
		{
			name: "cn", endpoint: "cn", fixture: "cn.json", regionID: "2",
			pageID: "coros.com/status/cn", global: adapters.HealthMajor,
			components: 22, timestamp: 1798526420,
		},
		{
			name: "eu", endpoint: "eu", fixture: "eu.json", regionID: "3",
			pageID: "coros.com/status/eu", global: adapters.HealthMajor,
			components: 18, timestamp: 1798526421,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := fixture(t, tc.fixture)
			srv, adapter, state := serveCoros(t,
				func(int) string { return "test-token" },
				func(string) bool { return true },
				func(r *http.Request) (int, string) {
					if got := r.URL.Query().Get("regionId"); got != tc.regionID {
						t.Errorf("regionId = %q, want %q", got, tc.regionID)
					}
					if r.Header.Get("Referer") != "http://"+r.Host+"/status" {
						t.Errorf("Referer = %q", r.Header.Get("Referer"))
					}
					return http.StatusOK, string(body)
				},
			)
			rep, err := adapter.Fetch(context.Background(), adapters.Target{
				URL: srv.URL + "/status", Endpoint: tc.endpoint, Kind: KindCoros,
			})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}

			if rep.Global != tc.global {
				t.Errorf("Global = %q, want %q", rep.Global, tc.global)
			}
			if !rep.ReplaceComponents {
				t.Error("ReplaceComponents = false, want true")
			}
			if rep.PageID != tc.pageID {
				t.Errorf("PageID = %q, want %q", rep.PageID, tc.pageID)
			}
			if rep.HTTPStatus != http.StatusOK {
				t.Errorf("HTTPStatus = %d, want 200", rep.HTTPStatus)
			}
			if len(rep.Incidents) != 0 {
				t.Errorf("incidents = %d, want none", len(rep.Incidents))
			}
			if !rep.SourceUpdatedAt.Equal(time.Unix(tc.timestamp, 0).UTC()) {
				t.Errorf("SourceUpdatedAt = %v, want %v", rep.SourceUpdatedAt, time.Unix(tc.timestamp, 0).UTC())
			}
			if string(rep.Raw) != string(body) {
				t.Errorf("Raw does not match the API response")
			}
			if len(rep.Components) != tc.components {
				t.Fatalf("components = %d, want %d", len(rep.Components), tc.components)
			}
			for i, c := range rep.Components {
				if c.Position != i+1 {
					t.Errorf("component %s position = %d, want %d", c.Name, c.Position, i+1)
				}
				if strings.TrimSpace(c.Name) == "" || c.SourceID == "" {
					t.Errorf("component has no name or source id: %+v", c)
				}
				if !c.ChangedAt.Equal(time.Unix(tc.timestamp, 0).UTC()) {
					t.Errorf("component %s ChangedAt = %v", c.Name, c.ChangedAt)
				}
			}
			pageHits, apiHits := state.counts()
			if pageHits != 1 || apiHits != 1 {
				t.Errorf("hits page=%d api=%d, want 1 and 1", pageHits, apiHits)
			}

			byID := map[string]adapters.ComponentStatus{}
			for _, c := range rep.Components {
				byID[c.SourceID] = c
			}
			if got := byID["2"].Name; got != "Strava" {
				t.Errorf("type 2 name = %q, want Strava", got)
			}
			switch tc.name {
			case "us":
				if got := byID["6"]; got.Name != "Relive" || got.Status != adapters.HealthDegraded {
					t.Errorf("Relive = %+v, want degraded", got)
				}
			case "cn":
				if got := byID["6"]; got.Name != "Relive" || got.Status != adapters.HealthMajor {
					t.Errorf("Relive = %+v, want major", got)
				}
				if got := byID["17"]; got.Name != "Codoon" || got.Status != adapters.HealthOK {
					t.Errorf("Codoon = %+v", got)
				}
				if got := byID["18"]; got.Name != "2bulu" {
					t.Errorf("type 18 = %+v", got)
				}
				if got := byID["23"]; got.Name != "第一赛道" {
					t.Errorf("type 23 name = %q", got.Name)
				}
			case "eu":
				if got := byID["6"]; got.Name != "Relive" || got.Status != adapters.HealthDegraded {
					t.Errorf("Relive = %+v, want degraded", got)
				}
				if got := byID["21"]; got.Name != "Athletics" || got.Status != adapters.HealthMajor {
					t.Errorf("Athletics = %+v, want major", got)
				}
			}
		})
	}
}

func TestCorosStatusVocabulary(t *testing.T) {
	cases := []struct {
		name string
		raw  int
		want adapters.Health
	}{
		{"up and running", 1, adapters.HealthOK},
		{"limited", 2, adapters.HealthDegraded},
		{"major outage", 3, adapters.HealthMajor},
		{"zero", 0, adapters.HealthUnknown},
		{"unknown value", 9, adapters.HealthUnknown},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, adapter, _ := jsonServer(t, fmt.Sprintf(
				`{"code":200,"data":[{"type":2,"status":%d,"timestamp":1798526416}]}`, tc.raw))
			rep, err := adapter.Fetch(context.Background(), adapters.Target{
				URL: srv.URL + "/status", Endpoint: "us",
			})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.Global != tc.want {
				t.Errorf("Global = %q, want %q", rep.Global, tc.want)
			}
			if len(rep.Components) != 1 || rep.Components[0].Status != tc.want {
				t.Errorf("components = %+v, want %q", rep.Components, tc.want)
			}
		})
	}
}

func TestCorosUnknownTypeKeepsItsNumber(t *testing.T) {
	srv, adapter, _ := jsonServer(t,
		`{"code":200,"data":[{"type":99,"status":1,"timestamp":1798526416}]}`)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/status", Endpoint: "us",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Components[0].Name != "Service 99" || rep.Components[0].SourceID != "99" {
		t.Errorf("component = %+v", rep.Components[0])
	}
}

func TestCorosIncludeFilter(t *testing.T) {
	srv, adapter, _ := jsonServer(t,
		`{"code":200,"data":[{"type":2,"status":1,"timestamp":1798526416},{"type":6,"status":2,"timestamp":1798526416},{"type":8,"status":1,"timestamp":1798526416}]}`)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/status", Endpoint: "us", Include: []string{"  RELIVE  "},
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rep.Components) != 1 {
		t.Fatalf("components = %d, want only the one asked for", len(rep.Components))
	}
	if rep.Components[0].Name != "Relive" || rep.Components[0].Status != adapters.HealthDegraded {
		t.Errorf("component = %+v", rep.Components[0])
	}
	if rep.Components[0].Position != 2 {
		t.Errorf("position = %d, want its place on the page (2)", rep.Components[0].Position)
	}
	if rep.Global != adapters.HealthDegraded {
		t.Errorf("Global = %q, want the unfiltered page status", rep.Global)
	}
}

func TestCorosRefreshesTokenOnceOn403(t *testing.T) {
	srv, adapter, state := serveCoros(t,
		func(hit int) string { return fmt.Sprintf("token-%d", hit) },
		func(token string) bool { return token == "token-2" },
		func(r *http.Request) (int, string) {
			return http.StatusOK, `{"code":200,"data":[{"type":2,"status":1,"timestamp":1798526416}]}`
		},
	)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/status", Endpoint: "us",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	pageHits, apiHits := state.counts()
	if pageHits != 2 || apiHits != 2 {
		t.Errorf("hits page=%d api=%d, want 2 and 2", pageHits, apiHits)
	}
	if len(state.tokens) != 2 || state.tokens[0] != "token-1" || state.tokens[1] != "token-2" {
		t.Errorf("tokens sent = %v, want [token-1 token-2]", state.tokens)
	}
}

func TestCorosRetriesOnlyOnceOn403(t *testing.T) {
	srv, adapter, state := serveCoros(t,
		func(hit int) string { return fmt.Sprintf("token-%d", hit) },
		func(string) bool { return false },
		func(*http.Request) (int, string) { return http.StatusOK, `{}` },
	)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/status", Endpoint: "us",
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if rep.HTTPStatus != http.StatusForbidden {
		t.Errorf("HTTPStatus = %d, want 403", rep.HTTPStatus)
	}
	pageHits, apiHits := state.counts()
	if pageHits != 2 || apiHits != 2 {
		t.Errorf("hits page=%d api=%d, want 2 and 2", pageHits, apiHits)
	}
}

func TestCorosPageErrors(t *testing.T) {
	t.Run("missing cookie", func(t *testing.T) {
		srv, adapter, state := serveCoros(t,
			func(int) string { return "" },
			func(string) bool { return true },
			func(*http.Request) (int, string) { return http.StatusOK, `{}` },
		)
		_, err := adapter.Fetch(context.Background(), adapters.Target{
			URL: srv.URL + "/status", Endpoint: "us",
		})
		if err == nil || !strings.Contains(err.Error(), "csrfToken") {
			t.Fatalf("error = %v, want a missing csrfToken cookie", err)
		}
		pageHits, apiHits := state.counts()
		if pageHits != 1 || apiHits != 0 {
			t.Errorf("hits page=%d api=%d, want 1 and 0", pageHits, apiHits)
		}
	})

	t.Run("page http error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		rep, err := NewCoros(srv.Client()).Fetch(context.Background(), adapters.Target{
			URL: srv.URL + "/status", Endpoint: "us",
		})
		if err == nil {
			t.Fatal("expected an error")
		}
		if rep.HTTPStatus != http.StatusTooManyRequests {
			t.Errorf("HTTPStatus = %d, want 429", rep.HTTPStatus)
		}
		if rep.RetryAfter != time.Minute {
			t.Errorf("RetryAfter = %v, want 1m", rep.RetryAfter)
		}
	})
}

func TestCorosRejects(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"api error", `{"code":100,"message":"bad region","data":[]}`, "code 100"},
		{"no services", `{"code":200,"data":[]}`, "lists no services"},
		{"not json", `<html>nope</html>`, "decode json"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, adapter, _ := jsonServer(t, tc.body)
			_, err := adapter.Fetch(context.Background(), adapters.Target{
				URL: srv.URL + "/status", Endpoint: "us",
			})
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestCorosAPIHTTPError(t *testing.T) {
	srv, adapter, _ := serveCoros(t,
		func(int) string { return "test-token" },
		func(string) bool { return true },
		func(*http.Request) (int, string) {
			return http.StatusTooManyRequests, `{"message":"slow down"}`
		},
	)
	rep, err := adapter.Fetch(context.Background(), adapters.Target{
		URL: srv.URL + "/status", Endpoint: "us",
	})
	if err == nil {
		t.Fatal("expected an error on HTTP 429")
	}
	if rep.HTTPStatus != http.StatusTooManyRequests {
		t.Errorf("HTTPStatus = %d, want 429", rep.HTTPStatus)
	}
}

func TestCorosRegions(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		query    string
		wantID   string
		wantPage string
	}{
		{"us slug", "us", "", "1", "coros.com/status/us"},
		{"us id", "1", "", "1", "coros.com/status/us"},
		{"cn slug", " CN ", "", "2", "coros.com/status/cn"},
		{"cn id", "2", "", "2", "coros.com/status/cn"},
		{"eu slug", "eu", "", "3", "coros.com/status/eu"},
		{"eu id", "3", "", "3", "coros.com/status/eu"},
		{"url query", "", "region=cn", "2", "coros.com/status/cn"},
		{"endpoint wins", "eu", "region=cn", "3", "coros.com/status/eu"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, adapter, _ := serveCoros(t,
				func(int) string { return "test-token" },
				func(string) bool { return true },
				func(r *http.Request) (int, string) {
					if got := r.URL.Query().Get("regionId"); got != tc.wantID {
						t.Errorf("regionId = %q, want %q", got, tc.wantID)
					}
					return http.StatusOK, `{"code":200,"data":[{"type":2,"status":1,"timestamp":1798526416}]}`
				},
			)
			target := adapters.Target{URL: srv.URL + "/status", Endpoint: tc.endpoint}
			if tc.query != "" {
				target.URL += "?" + tc.query
			}
			rep, err := adapter.Fetch(context.Background(), target)
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if rep.PageID != tc.wantPage {
				t.Errorf("PageID = %q, want %q", rep.PageID, tc.wantPage)
			}
		})
	}

	t.Run("missing region", func(t *testing.T) {
		srv, adapter, _ := jsonServer(t, `{"code":200,"data":[]}`)
		_, err := adapter.Fetch(context.Background(), adapters.Target{URL: srv.URL + "/status"})
		if err == nil || !strings.Contains(err.Error(), "names no region") {
			t.Fatalf("error = %v, want a missing region error", err)
		}
	})

	t.Run("unknown region", func(t *testing.T) {
		srv, adapter, _ := jsonServer(t, `{"code":200,"data":[]}`)
		_, err := adapter.Fetch(context.Background(), adapters.Target{
			URL: srv.URL + "/status", Endpoint: "mars",
		})
		if err == nil || !strings.Contains(err.Error(), "unknown region") {
			t.Fatalf("error = %v, want an unknown region error", err)
		}
	})

	t.Run("bad url", func(t *testing.T) {
		adapter := NewCoros(nil)
		_, err := adapter.Fetch(context.Background(), adapters.Target{
			URL: "not a url", Endpoint: "us",
		})
		if err == nil {
			t.Fatal("expected an error for a url without a scheme or host")
		}
	})
}
