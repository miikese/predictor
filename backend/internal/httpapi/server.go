package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"betpredictor/backend/internal/forecast"
	"betpredictor/backend/internal/predictionengine"
	"betpredictor/backend/internal/repository"
	"github.com/jackc/pgx/v5"
)

type Server struct {
	repo              *repository.Repository
	location          *time.Location
	liveProviderCount int
	logger            *slog.Logger
	frontend          fs.FS
	forecaster        forecastGenerator
}

type forecastGenerator interface {
	Generate(context.Context, int64, string, time.Time) (forecast.Stored, error)
	CurrentModel(context.Context) (predictionengine.Model, error)
}

func New(
	repo *repository.Repository,
	timezone string,
	liveProviderCount int,
	frontend fs.FS,
	logger *slog.Logger,
	forecaster forecastGenerator,
) (*Server, error) {
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("load timezone: %w", err)
	}
	return &Server{
		repo: repo, location: location, liveProviderCount: liveProviderCount,
		frontend: frontend, logger: logger, forecaster: forecaster,
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /ready", s.ready)
	mux.HandleFunc("GET /api/v1/matches", s.matches)
	mux.HandleFunc("GET /api/v1/forecasts", s.forecasts)
	mux.HandleFunc("GET /api/v1/forecasts/strongest", s.strongestForecasts)
	mux.HandleFunc("GET /api/v1/performance", s.performance)
	mux.HandleFunc("GET /api/v1/coverage", s.coverage)
	mux.HandleFunc("GET /api/v1/status", s.status)
	mux.HandleFunc("POST /predict", s.predict)
	if s.frontend != nil {
		mux.Handle("GET /", http.FileServerFS(s.frontend))
	}
	return s.middleware(mux)
}

func (s *Server) predict(w http.ResponseWriter, r *http.Request) {
	if s.forecaster == nil {
		writeError(w, http.StatusServiceUnavailable, "engine_unavailable", "Prediction engine is unavailable")
		return
	}
	var request struct {
		MatchID int64 `json:"match_id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.MatchID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "A positive match_id is required")
		return
	}
	stored, err := s.forecaster.Generate(
		r.Context(), request.MatchID, "manual", time.Now().UTC(),
	)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "match_not_found", "Match was not found")
		return
	}
	if errors.Is(err, repository.ErrPredictionClosed) {
		writeError(
			w,
			http.StatusConflict,
			"prediction_closed",
			"Predictions can only be created before kickoff for scheduled matches",
		)
		return
	}
	if err != nil {
		s.logger.Error("generate prediction", "error", err)
		writeError(w, http.StatusBadGateway, "prediction_failed", "Prediction engine could not produce a result")
		return
	}
	var output map[string]any
	if err := json.Unmarshal(stored.Output, &output); err != nil {
		writeError(w, http.StatusInternalServerError, "encoding_failed", "Could not encode prediction")
		return
	}
	output["prediction_id"] = stored.PredictionID
	output["generated_at"] = stored.GeneratedAt
	writeJSON(w, http.StatusOK, envelope{Data: output})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, envelope{Data: map[string]string{"status": "ok"}})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if err := s.repo.Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable", "Database is not ready")
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]string{"status": "ready"}})
}

func (s *Server) matches(w http.ResponseWriter, r *http.Request) {
	dateText := r.URL.Query().Get("date")
	if dateText == "" {
		dateText = time.Now().In(s.location).Format(time.DateOnly)
	}
	date, err := time.ParseInLocation(time.DateOnly, dateText, s.location)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_date", "Date must use YYYY-MM-DD")
		return
	}
	items, err := s.repo.MatchesBetween(r.Context(), date.UTC(), date.AddDate(0, 0, 1).UTC())
	if err != nil {
		s.logger.Error("list matches", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load matches")
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: items, Meta: map[string]any{"date": dateText, "count": len(items)}})
}

func (s *Server) coverage(w http.ResponseWriter, r *http.Request) {
	items, err := s.repo.Coverage(r.Context())
	if err != nil {
		s.logger.Error("list coverage", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load data coverage")
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: items, Meta: map[string]any{"count": len(items)}})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	providers, err := s.repo.ProviderStatuses(r.Context())
	if err != nil {
		s.logger.Error("list provider status", "error", err)
		writeError(w, http.StatusInternalServerError, "query_failed", "Could not load provider status")
		return
	}
	message := "Live provider configured"
	if s.liveProviderCount == 0 {
		message = "No live provider configured. CSV-imported data remains available."
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{
		"live_provider_configured": s.liveProviderCount > 0,
		"message":                  message,
		"providers":                providers,
	}})
}

type envelope struct {
	Data  any            `json:"data,omitempty"`
	Meta  map[string]any `json:"meta,omitempty"`
	Error *apiError      `json:"error,omitempty"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSONStatus(w, status, envelope{Error: &apiError{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, value envelope) {
	writeJSONStatus(w, status, value)
}

func writeJSONStatus(w http.ResponseWriter, status int, value envelope) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), geolocation=(), microphone=()")
		if r.URL.Path == "/manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		w.Header().Set(
			"Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; "+
				"script-src 'self'; connect-src 'self'; worker-src 'self'; manifest-src 'self'; "+
				"object-src 'none'; base-uri 'self'; frame-ancestors 'none'",
		)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
		if !strings.HasPrefix(r.URL.Path, "/health") {
			s.logger.Info("http request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(started))
		}
	})
}

func Frontend(directory string) (fs.FS, error) {
	frontend := osDirFS(directory)
	if _, err := fs.Stat(frontend, "index.html"); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("frontend index not found in %s", directory)
		}
		return nil, err
	}
	return frontend, nil
}

var osDirFS = func(directory string) fs.FS { return fs.FS(os.DirFS(directory)) }
