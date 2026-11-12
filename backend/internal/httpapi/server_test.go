package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"betpredictor/backend/internal/forecast"
	"betpredictor/backend/internal/predictionengine"
	"betpredictor/backend/internal/repository"
)

func TestHealth(t *testing.T) {
	server := &Server{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	request := httptest.NewRequest(http.MethodGet, "/health", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", response.Code)
	}
}

func TestSecurityHeadersAndAPINoStore(t *testing.T) {
	server := &Server{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	request := httptest.NewRequest(http.MethodGet, "/api/unknown", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	for _, name := range []string{
		"Content-Security-Policy", "Permissions-Policy", "Referrer-Policy",
		"X-Content-Type-Options", "X-Frame-Options",
	} {
		if response.Header().Get(name) == "" {
			t.Fatalf("expected %s header", name)
		}
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected API no-store cache policy")
	}
}

func TestInstallableFrontendAssetsAreServed(t *testing.T) {
	frontend := fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html><title>BetPredictor</title>")},
		"manifest.webmanifest": {Data: []byte(`{"name":"BetPredictor"}`)},
		"service-worker.js":    {Data: []byte("self.addEventListener('fetch', () => {})")},
		"icons/icon-192.png":   {Data: []byte("png")},
		"icons/icon-512.png":   {Data: []byte("png")},
	}
	server := &Server{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)), frontend: frontend,
	}
	for _, path := range []string{
		"/", "/manifest.webmanifest", "/service-worker.js",
		"/icons/icon-192.png", "/icons/icon-512.png",
	} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("expected %s to return 200, got %d", path, response.Code)
		}
		if path == "/manifest.webmanifest" &&
			!strings.HasPrefix(response.Header().Get("Content-Type"), "application/manifest+json") {
			t.Fatalf("unexpected manifest content type %q", response.Header().Get("Content-Type"))
		}
	}
}

type closedForecaster struct{}

func (closedForecaster) Generate(
	context.Context, int64, string, time.Time,
) (forecast.Stored, error) {
	return forecast.Stored{}, repository.ErrPredictionClosed
}

func (closedForecaster) CurrentModel(context.Context) (predictionengine.Model, error) {
	return predictionengine.Model{}, nil
}

func TestPredictRejectsPostKickoffGeneration(t *testing.T) {
	server := &Server{
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		forecaster: closedForecaster{},
	}
	request := httptest.NewRequest(http.MethodPost, "/predict", strings.NewReader(`{"match_id":7}`))
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d", response.Code)
	}
}

func TestAnalystViewAndStrengthAreProbabilityBased(t *testing.T) {
	output, err := json.Marshal(map[string]any{
		"status": "predicted",
		"prediction": map[string]any{
			"1x2":            map[string]float64{"home": 0.55, "draw": 0.25, "away": 0.20},
			"expected_goals": map[string]float64{"home": 1.7, "away": 0.9},
			"btts":           map[string]float64{"yes": 0.48, "no": 0.52},
			"over_under": map[string]any{
				"2.5": map[string]float64{"over": 0.61, "under": 0.39},
			},
		},
		"disclaimer": "Forecasts are estimates.",
	})
	if err != nil {
		t.Fatal(err)
	}
	view, err := buildForecastView(repository.ForecastRecord{
		PredictionID: 1, MatchID: 2, HomeTeam: "Atlas", AwayTeam: "Rovers",
		Confidence: "high", DataQuality: "good", Output: output,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view.Analysis.Headline, "Atlas") || view.StrengthScore <= 0 {
		t.Fatalf("unexpected analyst view: %#v", view)
	}
	if !strings.Contains(view.Analysis.GoalOutlook, "over 2.5") {
		t.Fatalf("unexpected goal outlook: %q", view.Analysis.GoalOutlook)
	}
	notes := strings.Join(view.Analysis.Notes, " ")
	if !strings.Contains(notes, "Expected goals") || !strings.Contains(notes, "Both-teams-to-score") {
		t.Fatalf("expected traceable analyst evidence, got %q", notes)
	}
}

func TestPerformanceUsesLogLossAndMulticlassBrier(t *testing.T) {
	group := &performanceAccumulator{
		modelName: "model", modelVersion: "1",
		rows: []performanceRow{
			{probabilities: map[string]float64{"home": 0.7, "draw": 0.2, "away": 0.1}, actual: "home"},
			{probabilities: map[string]float64{"home": 0.2, "draw": 0.3, "away": 0.5}, actual: "draw"},
		},
	}
	view := calculatePerformance(group)
	if view.Status != "measured" || view.Evaluated != 2 {
		t.Fatalf("unexpected performance: %#v", view)
	}
	if view.LogLoss == nil || *view.LogLoss <= 0 || view.BrierScore == nil || *view.BrierScore <= 0 {
		t.Fatalf("expected positive proper scoring rules: %#v", view)
	}
}
