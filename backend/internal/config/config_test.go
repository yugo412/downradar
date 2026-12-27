package config

import (
	"testing"
	"time"
)

func TestSummaryProviderSettingsComeFromEnv(t *testing.T) {
	t.Setenv("OPENAI_MODEL", "test-model")
	t.Setenv("OPENAI_BASE_URL", "https://example.com/v1")
	t.Setenv("OPENAI_TIMEOUT", "45s")

	cfg := Load()
	if cfg.OpenAIModel != "test-model" {
		t.Errorf("OpenAIModel = %q", cfg.OpenAIModel)
	}
	if cfg.OpenAIBaseURL != "https://example.com/v1" {
		t.Errorf("OpenAIBaseURL = %q", cfg.OpenAIBaseURL)
	}
	if cfg.OpenAITimeout != 45*time.Second {
		t.Errorf("OpenAITimeout = %v", cfg.OpenAITimeout)
	}
}

func TestSummaryProviderSettingsHaveNoDefaults(t *testing.T) {
	t.Setenv("OPENAI_MODEL", "")
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_TIMEOUT", "")

	cfg := Load()
	if cfg.OpenAIModel != "" || cfg.OpenAIBaseURL != "" || cfg.OpenAITimeout != 0 {
		t.Errorf("provider settings have defaults: model=%q baseURL=%q timeout=%v",
			cfg.OpenAIModel, cfg.OpenAIBaseURL, cfg.OpenAITimeout)
	}
}

func TestSummaryEnabled(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "default", value: "", want: true},
		{name: "on", value: "true", want: true},
		{name: "off", value: "false", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SUMMARY_ENABLED", tt.value)
			if got := Load().SummaryEnabled; got != tt.want {
				t.Errorf("SummaryEnabled = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRateLimitWindowsComeFromEnv(t *testing.T) {
	t.Setenv("RATE_LIMIT_WINDOW", "2m")
	t.Setenv("LOGIN_RATE_LIMIT_WINDOW", "30m")
	t.Setenv("ACCOUNT_RATE_LIMIT_WINDOW", "12h")

	cfg := Load()
	if cfg.RateLimitWindow != 2*time.Minute {
		t.Errorf("RateLimitWindow = %v", cfg.RateLimitWindow)
	}
	if cfg.LoginWindow != 30*time.Minute {
		t.Errorf("LoginWindow = %v", cfg.LoginWindow)
	}
	if cfg.AccountWindow != 12*time.Hour {
		t.Errorf("AccountWindow = %v", cfg.AccountWindow)
	}
}

func TestRateLimitWindowsFallBackWhenUnsetOrInvalid(t *testing.T) {
	t.Setenv("RATE_LIMIT_WINDOW", "")
	t.Setenv("LOGIN_RATE_LIMIT_WINDOW", "not-a-duration")

	cfg := Load()
	if cfg.RateLimitWindow != time.Minute {
		t.Errorf("RateLimitWindow = %v, want the minute fallback", cfg.RateLimitWindow)
	}
	if cfg.LoginWindow != time.Hour {
		t.Errorf("LoginWindow = %v, want the hour fallback", cfg.LoginWindow)
	}
}

func TestFetchCadenceComesFromEnv(t *testing.T) {
	t.Setenv("POLL_INTERVAL", "30m")
	t.Setenv("ACTIVE_INTERVAL", "90s")

	cfg := Load()
	if cfg.PollInterval != 30*time.Minute {
		t.Errorf("PollInterval = %v", cfg.PollInterval)
	}
	if cfg.ActiveInterval != 90*time.Second {
		t.Errorf("ActiveInterval = %v", cfg.ActiveInterval)
	}
}

func TestFetchCadenceFallsBackWhenUnsetOrInvalid(t *testing.T) {
	t.Setenv("POLL_INTERVAL", "")
	t.Setenv("ACTIVE_INTERVAL", "not-a-duration")

	cfg := Load()
	if cfg.PollInterval != 15*time.Minute {
		t.Errorf("PollInterval = %v", cfg.PollInterval)
	}
	if cfg.ActiveInterval != 5*time.Minute {
		t.Errorf("ActiveInterval = %v", cfg.ActiveInterval)
	}
}
