package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	HTTPAddr              string
	DatabaseURL           string
	FrontendDir           string
	MigrationsDir         string
	EngineURL             string
	Timezone              string
	FixtureDaysAhead      int
	PredictionDaysAhead   int
	SyncInterval          time.Duration
	FootballDataAPIKey    string
	FootballDataBaseURL   string
	APIFootballAPIKey     string
	APIFootballBaseURL    string
	APIFootballDailyLimit int
}

func Load() (Config, error) {
	fixtureDays, err := envInt("FIXTURE_DAYS_AHEAD", 7)
	if err != nil {
		return Config{}, err
	}
	dailyLimit, err := envInt("API_FOOTBALL_DAILY_BUDGET", 100)
	if err != nil {
		return Config{}, err
	}
	predictionDays, err := envInt("PREDICTION_DAYS_AHEAD", 2)
	if err != nil {
		return Config{}, err
	}
	syncInterval, err := time.ParseDuration(env("SYNC_INTERVAL", "6h"))
	if err != nil {
		return Config{}, fmt.Errorf("SYNC_INTERVAL: %w", err)
	}
	if fixtureDays < 0 || fixtureDays > 30 {
		return Config{}, fmt.Errorf("FIXTURE_DAYS_AHEAD must be between 0 and 30")
	}
	if dailyLimit < 1 || dailyLimit > 100 {
		return Config{}, fmt.Errorf("API_FOOTBALL_DAILY_BUDGET must be between 1 and 100")
	}
	if predictionDays < 1 || predictionDays > 7 {
		return Config{}, fmt.Errorf("PREDICTION_DAYS_AHEAD must be between 1 and 7")
	}
	return Config{
		HTTPAddr:              env("HTTP_ADDR", ":8080"),
		DatabaseURL:           env("DATABASE_URL", "postgres://betpredictor:betpredictor@localhost:5432/betpredictor?sslmode=disable"),
		FrontendDir:           env("FRONTEND_DIR", "../frontend"),
		MigrationsDir:         env("MIGRATIONS_DIR", "../migrations"),
		EngineURL:             env("ENGINE_URL", "http://localhost:8000"),
		Timezone:              env("APP_TIMEZONE", "Africa/Casablanca"),
		FixtureDaysAhead:      fixtureDays,
		PredictionDaysAhead:   predictionDays,
		SyncInterval:          syncInterval,
		FootballDataAPIKey:    os.Getenv("FOOTBALL_DATA_API_KEY"),
		FootballDataBaseURL:   env("FOOTBALL_DATA_BASE_URL", "https://api.football-data.org/v4"),
		APIFootballAPIKey:     os.Getenv("API_FOOTBALL_API_KEY"),
		APIFootballBaseURL:    env("API_FOOTBALL_BASE_URL", "https://v3.football.api-sports.io"),
		APIFootballDailyLimit: dailyLimit,
	}, nil
}

func env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok && value != "" {
		return value
	}
	return fallback
}

func envInt(name string, fallback int) (int, error) {
	value := env(name, strconv.Itoa(fallback))
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", name, err)
	}
	return parsed, nil
}
