package config

import "testing"

func TestLoadWithoutProviderKeys(t *testing.T) {
	t.Setenv("FOOTBALL_DATA_API_KEY", "")
	t.Setenv("API_FOOTBALL_API_KEY", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FootballDataAPIKey != "" || cfg.APIFootballAPIKey != "" {
		t.Fatal("providers must remain disabled without keys")
	}
}

func TestRejectsBudgetAboveProviderLimit(t *testing.T) {
	t.Setenv("API_FOOTBALL_DAILY_BUDGET", "101")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid budget error")
	}
}

func TestRejectsPredictionWindowBeyondSevenDays(t *testing.T) {
	t.Setenv("PREDICTION_DAYS_AHEAD", "8")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid prediction window error")
	}
}
