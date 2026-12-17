package aws

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
	"unicode/utf16"

	"downradar.info/backend/internal/adapters"
)

func serve(t *testing.T, body []byte, status int, retryAfter string) *AWS {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return &AWS{client: srv.Client(), url: srv.URL}
}

func TestAWSReadsCurrentEvents(t *testing.T) {
	body := []byte(`[{
		"arn": "arn:aws:health:me-central-1::event/MULTIPLE_SERVICES/one",
		"date": "1772369485",
		"service_name": "Multiple services",
		"region_name": "UAE",
		"summary": "Region Availability",
		"status": "3",
		"impacted_services": {
			"cloudwatch-me-central-1": {"service_name": "Amazon CloudWatch", "current": "3", "max": "3"},
			"s3-me-central-1": {"service_name": "Amazon Simple Storage Service", "current": "3", "max": "3"}
		}
	}]`)
	adapter := serve(t, body, http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{URL: "https://health.aws.amazon.com/health/status"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthMajor {
		t.Errorf("Global = %q, want major while a current event is open", rep.Global)
	}
	if !rep.ReplaceComponents {
		t.Error("ReplaceComponents = false, want true")
	}
	if len(rep.Components) != 2 {
		t.Fatalf("components = %d, want the two impacted services", len(rep.Components))
	}
	if rep.Components[0].SourceID != "cloudwatch-me-central-1" ||
		rep.Components[0].Name != "Amazon CloudWatch" ||
		rep.Components[0].Status != adapters.HealthMajor ||
		rep.Components[0].Group != "UAE" {
		t.Errorf("first component = %+v", rep.Components[0])
	}
	if len(rep.Incidents) != 1 {
		t.Fatalf("incidents = %d, want 1", len(rep.Incidents))
	}
	incident := rep.Incidents[0]
	if incident.SourceID != "arn:aws:health:me-central-1::event/MULTIPLE_SERVICES/one" {
		t.Errorf("incident id = %q", incident.SourceID)
	}
	if incident.Impact != "UAE" {
		t.Errorf("impact = %q, want UAE", incident.Impact)
	}
	if !incident.StartedAt.Equal(time.Unix(1772369485, 0).UTC()) {
		t.Errorf("started = %s", incident.StartedAt)
	}
}

func TestAWSCalmWhenThereAreNoCurrentEvents(t *testing.T) {
	adapter := serve(t, []byte(`[]`), http.StatusOK, "")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rep.Global != adapters.HealthOK {
		t.Errorf("Global = %q, want ok", rep.Global)
	}
	if len(rep.Incidents) != 0 {
		t.Errorf("incidents = %+v, want none", rep.Incidents)
	}
}

func TestAWSDecodesUTF16(t *testing.T) {
	body := []byte(`[{"date":"1772369485"}]`)
	units := utf16.Encode([]rune(string(body)))
	encoded := make([]byte, 2+len(units)*2)
	encoded[0], encoded[1] = 0xff, 0xfe
	for i, unit := range units {
		binary.LittleEndian.PutUint16(encoded[2+i*2:], unit)
	}

	decoded, err := decodeUTF16(encoded)
	if err != nil {
		t.Fatalf("decodeUTF16: %v", err)
	}
	var events []awsEvent
	if err := json.Unmarshal(decoded, &events); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if len(events) != 1 || events[0].Date != "1772369485" {
		t.Errorf("events = %+v", events)
	}
}

func TestAWSReportsAnApiError(t *testing.T) {
	adapter := serve(t, []byte(`busy`), http.StatusServiceUnavailable, "120")

	rep, err := adapter.Fetch(context.Background(), adapters.Target{})
	if err == nil {
		t.Fatal("Fetch returned no error for a 503")
	}
	if rep.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("HTTPStatus = %d, want 503", rep.HTTPStatus)
	}
	if rep.RetryAfter != 2*time.Minute {
		t.Errorf("RetryAfter = %v, want 2m", rep.RetryAfter)
	}
}
